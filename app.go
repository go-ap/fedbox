package fedbox

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"

	"git.sr.ht/~mariusor/lw"
	m "git.sr.ht/~mariusor/servermux"
	w "git.sr.ht/~mariusor/wrapper"
	vocab "github.com/go-ap/activitypub"
	"github.com/go-ap/cache"
	"github.com/go-ap/errors"
	"github.com/go-ap/fedbox/internal/config"
	"github.com/go-ap/processing"
	"github.com/go-chi/chi/v5"
)

func init() {
	// set local path typer to validate collections
	processing.Typer = pathTyper{}
}

type LogFn func(string, ...any)

type canStore = cache.CanStore

type FedBOX struct {
	*Base

	server m.Server
	R      chi.Router
	caches canStore

	maintenanceMode atomic.Bool
	shuttingDown    atomic.Bool
}

func initHttpServer(app *FedBOX) (m.Server, error) {
	setters := []m.SetFn{m.Handler(app.R)}

	lwCtx := lw.Ctx{}
	if app.Conf.Secure {
		if len(app.Conf.CertPath)+len(app.Conf.KeyPath) > 0 {
			setters = append(setters, m.WithTLSCert(app.Conf.CertPath, app.Conf.KeyPath))
			lwCtx["TLS"] = true
		} else {
			app.Conf.Secure = false
		}
	}

	// NOTE(marius): we now set-up a default socket listener
	if !app.Conf.Env.IsTest() {
		_ = os.RemoveAll(app.Conf.InternalSocketPath())
		setters = append(setters, m.OnSocket(app.Conf.InternalSocketPath()))
	}

	listenHTTP := app.Conf.HTTPListen()
	if len(listenHTTP) == 0 {
		return nil, errors.Newf("No valid HTTP listen configurations")
	}
	for _, pathOrHost := range listenHTTP {
		if pathOrHost == "systemd" {
			lwCtx["systemd"] = true
			setters = append(setters, m.OnSystemd())
		} else if filepath.IsAbs(pathOrHost) {
			dir := filepath.Dir(pathOrHost)
			lwCtx["socket"] = pathOrHost
			if _, err := os.Stat(dir); err == nil {
				setters = append(setters, m.OnSocket(pathOrHost))
			}
		} else {
			lwCtx["host"] = app.Conf.ListenHost
			lwCtx["port"] = app.Conf.HTTPPort
			setters = append(setters, m.OnTCP(pathOrHost))
		}
	}

	httpSrv, err := m.HttpServer(setters...)
	if err != nil {
		return nil, err
	}
	app.Logger.WithContext(lwCtx).Debugf("Accepting HTTP requests")
	return httpSrv, nil
}

// New instantiates a new FedBOX instance
func New(ctl *Base) (*FedBOX, error) {
	if ctl == nil {
		return nil, errors.Newf("invalid initializer")
	}
	db := ctl.Storage
	if db == nil {
		return nil, errors.Newf("invalid storage")
	}
	conf := ctl.Conf

	if ctl.in == nil {
		ctl.in = os.Stdin
	}
	if ctl.out == nil {
		ctl.out = os.Stdout
	}
	if ctl.err == nil {
		ctl.err = os.Stderr
	}
	app := FedBOX{
		Base:   ctl,
		R:      chi.NewRouter(),
		caches: cache.New(conf.RequestCache),
	}

	app.debugMode.Store(conf.Env.IsDev())

	if err := app.Storage.Open(); err != nil {
		return nil, err
	}

	if err := ctl.LoadServiceActor(); err != nil && !errors.IsNotFound(err) {
		return nil, err
	}

	app.R.Group(app.Routes())

	muxSetters := make([]m.MuxFn, 0, 1)
	if !(app.Conf.Env.IsTest() || app.Conf.Env.IsDev()) {
		muxSetters = append(muxSetters, m.GracefulWait(app.Conf.TimeOut))
	}

	// NOTE(marius): we initialize the HTTP Server
	httpSrv, err := initHttpServer(&app)
	if err != nil {
		return nil, err
	}
	muxSetters = append(muxSetters, m.WithServer(httpSrv))

	sshServ, err := initSSHServer(&app)
	if err != nil {
		app.Logger.WithContext(lw.Ctx{"err": err}).Errorf("unable to open SSH connection")
	}
	if sshServ != nil {
		// NOTE(marius): if the SSH Server could be initialized
		muxSetters = append(muxSetters, m.WithServer(sshServ))
	}

	app.server, err = m.Mux(muxSetters...)
	if err != nil {
		return nil, err
	}

	return &app, nil
}

func (fb *FedBOX) Pause() error {
	if fb.maintenanceMode.Load() {
		// restart everything
		fb.Storage.Close()
	} else {
		return fb.Storage.Open()
	}
	return nil
}

// Stop
func (f *FedBOX) Stop(ctx context.Context) error {
	f.Storage.Close()

	f.shuttingDown.Store(true)
	defer func() {
		_ = os.RemoveAll(f.Conf.PidPath())
		_ = os.RemoveAll(f.Conf.InternalSocketPath())
		if filepath.IsAbs(f.Conf.SocketPath) {
			if _, err := os.Stat(f.Conf.SocketPath); err == nil {
				_ = os.RemoveAll(f.Conf.SocketPath)
			}
		}
	}()

	return f.server.Stop(ctx)
}

func (f *FedBOX) reload() (err error) {
	err = config.Load(&f.Conf, ".")
	f.caches.Delete()
	return err
}

func IsProxyURL(i vocab.IRI) bool {
	return strings.ToLower(filepath.Base(i.String())) == strings.ToLower("proxyUrl")
}

// actorVerifier verifies if a [http.Request] contains information about an ActivityPub [vocab.Actor]
// that has operated it.
type actorVerifier interface {
	// Verify validates a request for the existence of an authorized ActivityPub [vocab.Actor] that has
	// operated it.
	Verify(*http.Request) (vocab.Item, error)
}

// Run is the wrapper for starting the web-server and handling signals
func (fb *FedBOX) Run(ctx context.Context) error {
	logCtx := lw.Ctx{}
	if fb.Conf.Version != "" {
		logCtx["version"] = fb.Conf.Version
	}
	if fb.Conf.StoragePath != "" {
		logCtx["path"] = fb.Conf.StoragePath
	}
	if fb.Conf.Storage != "" {
		logCtx["storage"] = fb.Conf.Storage
	}
	if fb.Conf.Storage != "" {
		logCtx["storage-cache"] = fb.Conf.StorageCache
	}
	if fb.Conf.Env != "" {
		logCtx["env"] = fb.Conf.Env
	}
	var cancelFn func()

	ctx, cancelFn = context.WithCancel(ctx)
	defer cancelFn()

	logger := fb.Logger.WithContext(lw.Ctx{"instance": fb.Conf.BaseURL})
	logger.WithContext(logCtx).Infof("Started")
	if err := fb.Conf.WritePid(); err != nil {
		logger.Warnf("Unable to write pid file: %s", err)
		logger.Warnf("Some CLI commands relying on it will not work")
	}

	exitWithErrOrInterrupt := func(err error, exit chan<- error) {
		if err == nil {
			err = w.Interrupt
		}
		exit <- err
	}

	err := w.RegisterSignalHandlers(w.SignalHandlers{
		syscall.SIGHUP: func(_ chan<- error) {
			logger.Debugf("SIGHUP received, reloading configuration")
			if err := fb.reload(); err != nil {
				logger.Errorf("Failed: %+s", err.Error())
			}
		},
		syscall.SIGUSR2: func(_ chan<- error) {
			isDebug := fb.debugMode.Load()
			fb.debugMode.Store(!isDebug)
			logger.WithContext(lw.Ctx{"debug": !isDebug}).Debugf("SIGUSR2 received, toggle debug mode")
		},
		syscall.SIGUSR1: func(_ chan<- error) {
			isMaintenance := fb.maintenanceMode.Load()
			fb.maintenanceMode.Store(!isMaintenance)

			logFn := logger.WithContext(lw.Ctx{"maintenance": !isMaintenance}).Debugf
			if err := fb.Pause(); err != nil {
				logFn = logger.WithContext(lw.Ctx{"err": err.Error()}).Warnf
			}
			logFn("SIGUSR1 received, toggle maintenance mode")
		},
		syscall.SIGINT: func(exit chan<- error) {
			if !(fb.Conf.Env.IsTest() || fb.Conf.Env.IsDev()) {
				logger = logger.WithContext(lw.Ctx{"wait": fb.Conf.TimeOut})
			}
			logger.Debugf("SIGINT received, interrupted")
			exitWithErrOrInterrupt(fb.Stop(ctx), exit)
		},
		syscall.SIGTERM: func(exit chan<- error) {
			if !(fb.Conf.Env.IsTest() || fb.Conf.Env.IsDev()) {
				logger = logger.WithContext(lw.Ctx{"wait": fb.Conf.TimeOut})
			}
			logger.Debugf("SIGTERM received, stopping with cleanup")
			exitWithErrOrInterrupt(fb.Stop(ctx), exit)
		},
		syscall.SIGQUIT: func(exit chan<- error) {
			logger.Debugf("SIGQUIT received, ungraceful force stopping")
			// NOTE(marius): to skip any graceful wait on the listening server, cancel the context first
			cancelFn()
			exitWithErrOrInterrupt(fb.Stop(ctx), exit)
		},
	}).Exec(ctx, fb.server.Start)
	if err == nil {
		logger.WithContext(logCtx).Infof("Stopped")
	}
	return err
}
