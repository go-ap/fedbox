package fedbox

import (
	"crypto"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	cache2 "git.sr.ht/~mariusor/cache"
	"git.sr.ht/~mariusor/lw"
	"git.sr.ht/~mariusor/mask"
	vocab "github.com/go-ap/activitypub"
	"github.com/go-ap/auth"
	"github.com/go-ap/client"
	"github.com/go-ap/client/debug"
	"github.com/go-ap/client/s2s"
	"github.com/go-ap/errors"
	ap "github.com/go-ap/fedbox/activitypub"
	"github.com/go-ap/filters"
	"github.com/go-ap/processing"
	"github.com/openshift/osin"
)

const pauseDuration = 500 * time.Millisecond

func (ctl *Base) SendSignalToServer(sig syscall.Signal) func() error {
	pid, err := ctl.Conf.ReadPid()
	if err != nil {
		return func() error {
			return err
		}
	}
	return func() error {
		err := syscall.Kill(pid, sig)
		time.Sleep(pauseDuration)
		return err
	}
}

func (ctl *Base) infFn(s string, p ...any) {
	if ctl.Logger != nil {
		ctl.Logger.Debugf(s, p...)
	}
}

func (ctl *Base) errFn(s string, p ...any) {
	if ctl.Logger != nil {
		ctl.Logger.Errorf(s, p...)
	}
}

type keyStorage interface {
	LoadKey(vocab.IRI) (crypto.PrivateKey, error)
}

func (ctl *Base) LoadLocalActorWithKey(actorIRI vocab.IRI) (*vocab.Actor, crypto.PrivateKey, error) {
	if ctl.Service.GetLink().Equal(actorIRI) && ctl.ServicePrivateKey != nil {
		return &ctl.Service, ctl.ServicePrivateKey, nil
	}
	signActorID := actorIRI
	fallbackActor := &ctl.Service
	fallbackKey := ctl.ServicePrivateKey

	signActor := &ctl.Service
	if maybeActorID, col := vocab.Split(actorIRI); filters.ValidCollection(col) {
		signActorID = maybeActorID
	}

	it, err := ctl.Storage.Load(signActorID)
	if err != nil {
		return fallbackActor, fallbackKey, err
	}
	act, err := vocab.ToActor(it)
	if err != nil {
		return fallbackActor, fallbackKey, err
	}
	signActor = act

	keyStore, ok := ctl.Storage.(keyStorage)
	if !ok {
		return signActor, nil, nil
	}

	prv, err := keyStore.LoadKey(signActorID)
	if err != nil {
		return signActor, prv, err
	}

	return signActor, prv, nil
}

func (ctl *Base) List(iris vocab.IRIs, types ...vocab.ActivityVocabularyType) (vocab.ItemCollection, error) {
	var typeFilter []vocab.ActivityVocabularyType
	if len(types) > 0 {
		typeFilter = loadPubTypes(types...)
	}
	var items vocab.ItemCollection
	var err error

	for _, iri := range iris {
		ff, _ := filters.FromIRI(iri)
		ff = append(ff, filters.HasType(typeFilter...))

		col, err := ctl.Storage.Load(ap.IRIWithFilters(iri, ap.ByType(typeFilter...)), ff...)
		if err != nil {
			return items, err
		}
		_ = vocab.OnItem(col, func(it vocab.Item) error {
			if !vocab.IsNil(it) {
				items = append(items, it)
			}
			return nil
		})
	}
	return items, err
}

func loadPubTypes(types ...vocab.ActivityVocabularyType) []vocab.ActivityVocabularyType {
	objectTyp := make(vocab.ActivityVocabularyTypes, 0)
	actorTyp := make(vocab.ActivityVocabularyTypes, 0)
	activityTyp := make(vocab.ActivityVocabularyTypes, 0)
	if len(types) == 0 {
		objectTyp = vocab.ObjectTypes
		actorTyp = vocab.ActorTypes
		activityTyp = vocab.ActivityTypes
	} else {
		for _, t := range types {
			if vocab.ObjectTypes.Match(t) {
				objectTyp = append(objectTyp, t)
			}
			if vocab.ActorTypes.Match(t) {
				actorTyp = append(actorTyp, t)
			}
			if vocab.ActivityTypes.Match(t) {
				activityTyp = append(activityTyp, t)
			}
			if strings.ToLower(string(t)) == strings.ToLower(string(vocab.ObjectType)) {
				objectTyp = vocab.ObjectTypes
			}
			if strings.ToLower(string(t)) == strings.ToLower(string(vocab.ActorType)) {
				actorTyp = vocab.ActorTypes
			}
			if strings.ToLower(string(t)) == strings.ToLower(string(vocab.ActivityType)) {
				activityTyp = vocab.ActivityTypes
			}
		}
	}
	return append(append(objectTyp, actorTyp...), activityTyp...)
}

func ActorClient(ctl *Base, actor vocab.Item) *client.C {
	var tr http.RoundTripper = &http.Transport{}
	if ctl.debugMode.Load() {
		tr = debug.New(debug.WithTransport(tr), debug.WithPath(ctl.Conf.StoragePath))
	}

	ll := ctl.Logger

	conf := ctl.Conf
	// NOTE(marius): in testing, use no cache
	if conf.RequestCache {
		var cacheStorage cache2.Storage = cache2.Mem(50 * MB)
		// NOTE(marius): in non-dev environments use disk storage
		if !conf.Env.IsDev() {
			cachePath, err := os.UserCacheDir()
			if err != nil {
				cachePath = os.TempDir()
			}
			cacheStorage = cache2.FS(filepath.Join(cachePath, strings.ToLower(conf.AppName), conf.Hostname))
		}
		tr = cache2.Private(tr, cacheStorage)
	}

	ua := fmt.Sprintf("%s@%s (+%s)", conf.BaseURL, conf.Version, ap.ProjectURL)
	baseClient := &http.Client{Transport: tr}

	initFns := []client.OptionFn{
		client.WithHTTPClient(baseClient),
		client.WithUserAgent(ua),
		client.SkipTLSValidation(!conf.Env.IsProd()),
	}

	if !isAnonymous(actor) {
		ll = ll.WithContext(lw.Ctx{"log": "HTTP-Sig", "actor": actor.GetLink()})
		var signActor *vocab.Actor
		var prv crypto.PrivateKey
		var err error
		if vocab.IsObject(actor) {
			signActor, err = vocab.ToActor(actor)
			if err == nil {
				prv, err = ctl.Storage.LoadKey(actor.GetLink())
			}
		} else {
			signActor, prv, err = ctl.LoadLocalActorWithKey(actor.GetLink())
		}
		if err != nil {
			ll.WithContext(lw.Ctx{"err": err}).Debugf("unable to load a valid actor and key for signing requests")
		}
		if prv != nil && signActor != nil {
			sig := s2s.New(
				s2s.WithActor(signActor, prv),
				s2s.WithCoveredComponents(s2s.FetchCoveredComponents...),
				s2s.WithLogger(ll.WithContext(lw.Ctx{"log": "signer"})),
			)
			initFns = append(initFns, client.WithAuthorizationFn(sig.SignRFC9421, sig.SignDraft))
		}
	}
	initFns = append(initFns, client.WithLogger(ll.WithContext(lw.Ctx{"log": "client"})))

	return client.New(initFns...)
}

const MB = 1024 * 1024 * 1024

var InternalIRI = vocab.IRI("https://fedbox/")

// GenerateID creates an IRI that can be used to uniquely identify the "it" item, based on the collection "col" and
// its creator "by"
func GenerateID(base vocab.IRI) func(it vocab.Item, by vocab.Item) (vocab.ID, error) {
	return func(it vocab.Item, by vocab.Item) (vocab.ID, error) {
		typ := it.GetType()

		var partOf vocab.IRI
		if vocab.ActivityTypes.Match(typ) || vocab.IntransitiveActivityTypes.Match(typ) {
			partOf = filters.ActivitiesType.IRI(base)
		} else if vocab.ActorTypes.Match(typ) || vocab.ActorType.Match(typ) {
			partOf = filters.ActorsType.IRI(base)
		} else {
			partOf = filters.ObjectsType.IRI(base)
		}
		return ap.GenerateID(it, partOf, by)
	}
}

func baseProcessorInitFns(ctl *Base, actor *vocab.Actor) []processing.OptionFn {
	baseIRI := ctl.Service.ID

	db := ctl.Storage
	l := ctl.Logger.WithContext(lw.Ctx{"log": "processing"})

	initFns := []processing.OptionFn{
		processing.WithLogger(l), processing.WithStorage(db),
		// NOTE(marius): don't clear the IDs on imported activities
		processing.AllowClientActivityIDs,
	}

	if baseIRI != "" && !baseIRI.Equal(auth.AnonymousActor.ID) {
		initFns = append(initFns, processing.WithIRI(baseIRI, InternalIRI), processing.WithIDGenerator(GenerateID(baseIRI)))
	}
	if ctl.keyGenerator != nil {
		initFns = append(initFns, processing.WithActorKeyGenerator(ctl.keyGenerator))
	}
	if !ctl.Conf.Env.IsProd() {
		initFns = append(initFns, processing.WithSynchronousProcessing)
	}
	if vocab.IsNil(actor) {
		actor = &ctl.Service
	}
	initFns = append(initFns, processing.WithClient(ActorClient(ctl, actor)))
	return initFns
}

func allowAll(_, _ vocab.Item) error { return nil }

func (ctl *Base) Importer(actor *vocab.Actor, onlyLocalSaves, skipInboundCollectionValidation bool) *processing.P {
	initFns := baseProcessorInitFns(ctl, actor)
	// NOTE(marius): we don't care about permissions at import time
	initFns = append(initFns, processing.WithAuthorizationCheckFn(allowAll))
	if onlyLocalSaves {
		// NOTE(marius): currently setting the retry count to a negative value
		// is the only way to avoid remote dissemination.
		initFns = append(initFns, processing.WithDisseminationRetryCount(-1))
	}
	if skipInboundCollectionValidation {
		// NOTE(marius): for saving the service actor we need to skip collection validation
		initFns = append(initFns, processing.WithoutInboundCollectionValidation)
	}
	return processing.New(initFns...)
}

func (ctl *Base) Saver(actor *vocab.Actor) *processing.P {
	return processing.New(baseProcessorInitFns(ctl, actor)...)
}

func (ctl *Base) AddActor(p, by *vocab.Actor, skipInboundCollectionValidation bool) (*vocab.Actor, error) {
	if ctl == nil || ctl.Storage == nil {
		return nil, errors.Errorf("invalid storage backend")
	}
	if isAnonymous(by) {
		self, err := ap.LoadActor(ctl.Storage, ap.DefaultServiceIRI(ctl.Conf.BaseURL))
		if err != nil {
			return nil, errors.NewNotFound(err, "unable to load current's instance Application actor")
		}
		if self.ID == "" {
			return nil, errors.NotFoundf("unable to load current's instance Application actor")
		}
		by = &self
	}
	if by.GetID() == "" {
		return nil, errors.NotFoundf("unable to load current's instance Application actor: %s", ctl.Conf.BaseURL)
	}

	create := ap.WrapObjectInCreate(p, by)
	outbox := vocab.Outbox.Of(by)
	if vocab.IsNil(outbox) {
		return nil, errors.Newf("unable to find Actor's outbox: %s", by)
	}

	_, err := ctl.Importer(by, false, skipInboundCollectionValidation).ProcessClientActivity(create, *by, outbox.GetLink())
	if err != nil && !errors.IsConflict(err) {
		return nil, err
	}
	return p, nil
}

func isAnonymous(author vocab.Item) bool {
	return auth.AnonymousActor.GetLink().Equals(author.GetLink(), false)
}

func (ctl *Base) AddObject(p *vocab.Object, author vocab.Actor) (*vocab.Object, error) {
	if ctl.Storage == nil {
		return nil, errors.Errorf("invalid storage backend")
	}
	if isAnonymous(author.GetLink()) {
		self, err := ap.LoadActor(ctl.Storage, ap.DefaultServiceIRI(ctl.Conf.BaseURL))
		if err != nil {
			return nil, errors.NewNotFound(err, "unable to load current's instance Application actor")
		}
		if self.ID == "" {
			return nil, errors.NotFoundf("unable to load current's instance Application actor")
		}
		author = self
	}
	if author.GetID() == "" {
		return nil, errors.NotFoundf("unable to load current's instance Application actor: %s", ctl.Conf.BaseURL)
	}

	processor := ctl.Saver(&author)
	outbox := vocab.Outbox.Of(author).GetLink()
	if vocab.IsNil(outbox) {
		return nil, errors.Newf("unable to find Actor's outbox: %s", author)
	}

	create := ap.WrapObjectInCreate(p, author)
	if _, err := processor.ProcessClientActivity(create, author, outbox); err != nil {
		return nil, err
	}
	return p, nil
}

func (ctl *Base) DeleteObjects(reason string, inReplyTo []string, ids ...vocab.IRI) error {
	invalidRemoveTypes := append(append(vocab.ActivityTypes, vocab.IntransitiveActivityTypes...), vocab.TombstoneType)
	self := ap.Self(vocab.IRI(ctl.Conf.BaseURL), AppName)

	d := new(vocab.Delete)
	d.Type = vocab.DeleteType
	d.To = vocab.ItemCollection{vocab.PublicNS}
	d.CC = make(vocab.ItemCollection, 0)
	if reason != "" {
		d.Content = vocab.DefaultLangValue(reason)
	}
	if len(inReplyTo) > 0 {
		replIRI := make(vocab.ItemCollection, 0)
		for _, repl := range inReplyTo {
			if _, err := url.Parse(repl); err != nil {
				continue
			}
			_ = replIRI.Append(vocab.IRI(repl))
		}
		d.InReplyTo = replIRI
	}
	d.Actor = self

	delItems := make(vocab.ItemCollection, 0)
	for _, iri := range ids {
		it, err := ctl.Storage.Load(iri)
		if err != nil {
			continue
		}
		// NOTE(marius): this should work if "it" is a collection or a single object
		_ = vocab.OnObject(it, func(o *vocab.Object) error {
			if invalidRemoveTypes.Match(o.GetType()) {
				return nil
			}
			d.To = o.To
			d.Bto = o.Bto
			d.CC = o.CC
			d.BCC = o.BCC
			if o.AttributedTo != nil {
				d.CC = append(d.CC, o.AttributedTo.GetLink())
			}
			return delItems.Append(o.GetLink())
		})
	}
	d.CC = append(d.CC, self.GetLink())
	if len(delItems) == 0 {
		return errors.NotFoundf("No items found to delete")
	}
	d.Object = delItems

	if _, err := ctl.Saver(&ctl.Service).ProcessClientActivity(d, self, vocab.Outbox.Of(d.Actor).GetLink()); err != nil {
		return err
	}

	//_ = printItem(d, "text")
	return nil
}

func (ctl *Base) operateOnObjects(fn func(col vocab.IRI, it vocab.Item) error, to vocab.IRI, from ...vocab.IRI) error {
	if !vocab.ValidCollectionIRI(to) {
		return errors.Newf("destination is not a valid collection %s", to)
	}
	_, err := ctl.Storage.Load(to)
	if err != nil {
		return err
	}

	for _, iri := range from {
		it, err := ctl.Storage.Load(iri.GetLink())
		if err != nil {
			return err
		}
		if vocab.IsItemCollection(it) {
			return vocab.OnCollectionIntf(it, func(col vocab.CollectionInterface) error {
				return ctl.operateOnObjects(fn, to, col.Collection().IRIs()...)
			})
		}
		if !vocab.IsObject(it) {
			return errors.Newf("Invalid object at IRI %s, %v", from, it)
		}

		if err = fn(to, it); err != nil {
			return err
		}
	}

	return nil
}

func (ctl *Base) MoveObjects(to vocab.IRI, from ...vocab.IRI) error {
	st, ok := ctl.Storage.(processing.CollectionStore)
	if !ok {
		return errors.Newf("invalid storage %T", ctl.Storage)
	}

	copyFn := func(col vocab.IRI, it vocab.Item) error {
		if err := st.AddTo(col.GetLink(), it); err != nil {
			return err
		}

		if err := ctl.Storage.Delete(it.GetLink()); err != nil {
			return err
		}
		return nil
	}
	return ctl.operateOnObjects(copyFn, to, from...)
}

func (ctl *Base) CopyObjects(to vocab.IRI, from ...vocab.IRI) error {
	st, ok := ctl.Storage.(processing.CollectionStore)
	if !ok {
		return errors.Newf("invalid storage %T", ctl.Storage)
	}

	copyFn := func(col vocab.IRI, it vocab.Item) error {
		err := st.AddTo(col.GetLink(), it)
		if err != nil {
			ctl.Logger.Errorf("Error: %s", err)
		}
		return nil
	}
	return ctl.operateOnObjects(copyFn, to, from...)
}

func (ctl *Base) DeleteClient(id string) error {
	iri := vocab.IRI(id)
	if _, err := iri.URL(); err != nil {
		iri = vocab.IRI(fmt.Sprintf("%s/%s/%s", ctl.Conf.BaseURL, filters.ActorsType, id))
	}
	err := ctl.DeleteObjects("Remove OAuth2 Client", nil, iri)
	if err != nil {
		return err
	}

	return ctl.Storage.RemoveClient(iri.String())
}

func (ctl *Base) ListClients() ([]osin.Client, error) {
	return ctl.Storage.ListClients()
}

func (ctl *Base) GenAuthToken(clientID, actorIdentifier string, _ any) (string, error) {
	if u, err := vocab.IRI(clientID).URL(); err == nil {
		if base := filepath.Base(u.Path); base != "." {
			clientID = base
		}
	}
	cl, err := ctl.Storage.GetClient(clientID)
	if err != nil {
		return "", err
	}

	now := time.Now().Truncate(time.Second).UTC()
	var f vocab.IRI
	if u, err := url.Parse(actorIdentifier); err == nil {
		f = vocab.IRI(u.String())
	} else {
		f = ap.SearchActorsIRI(ctl.Service.ID, ap.ByName(actorIdentifier), ap.ByType(vocab.ActorTypes...))
	}
	maybeActors, err := ctl.Storage.Load(f.GetLink())
	if err != nil {
		return "", err
	}
	if vocab.IsNil(maybeActors) {
		return "", errors.NotFoundf("not found")
	}
	var actor vocab.Item
	err = vocab.OnActor(maybeActors, func(act *vocab.Actor) error {
		actor = act
		return nil
	})
	if err != nil {
		return "", err
	}

	aud := &osin.AuthorizeData{
		Client:      cl,
		CreatedAt:   now,
		ExpiresIn:   86400,
		RedirectUri: cl.GetRedirectUri(),
		State:       "state",
	}

	// generate token code
	aud.Code, err = (&osin.AuthorizeTokenGenDefault{}).GenerateAuthorizeToken(aud)
	if err != nil {
		return "", err
	}

	// generate token directly
	ar := &osin.AccessRequest{
		Type:          osin.AUTHORIZATION_CODE,
		AuthorizeData: aud,
		Client:        cl,
		RedirectUri:   cl.GetRedirectUri(),
		Scope:         "scope",
		Authorized:    true,
		Expiration:    86400,
	}

	ad := &osin.AccessData{
		Client:        ar.Client,
		AuthorizeData: ar.AuthorizeData,
		AccessData:    ar.AccessData,
		ExpiresIn:     ar.Expiration,
		Scope:         ar.Scope,
		RedirectUri:   cl.GetRedirectUri(),
		CreatedAt:     now,
		UserData:      actor.GetLink(),
	}

	// generate access token
	ad.AccessToken, ad.RefreshToken, err = (&osin.AccessTokenGenDefault{}).GenerateAccessToken(ad, ar.GenerateRefresh)
	if err != nil {
		return "", err
	}
	// save authorize data
	if err = ctl.Storage.SaveAuthorize(aud); err != nil {
		return "", err
	}
	// save access token
	if err = ctl.Storage.SaveAccess(ad); err != nil {
		return "", err
	}

	return ad.AccessToken, nil
}

const URISeparator = "\n"

func (ctl *Base) AddClient(pw []byte, redirectUris []string, u any) (string, error) {
	var id string

	self := ap.Self(vocab.IRI(ctl.Conf.BaseURL), AppName)
	now := time.Now().UTC()
	name := "oauth-client-app"
	urls := make(vocab.ItemCollection, 0)

	for i, redirectUri := range redirectUris {
		if u, err := url.ParseRequestURI(redirectUri); err == nil {
			u.Path = filepath.Clean(u.Path)
			name = u.Host
			curURL := u.String()
			redirectUris[i] = curURL

			u.Path = ""
			_ = urls.Append(vocab.IRI(u.String()), vocab.IRI(curURL))
		}
	}
	p := &vocab.Application{
		Type:              vocab.ApplicationType,
		AttributedTo:      self.GetLink(),
		Audience:          vocab.ItemCollection{vocab.PublicNS},
		Generator:         self.GetLink(),
		Published:         now,
		PreferredUsername: vocab.DefaultLangValue(name),
		URL:               urls,
	}
	app, err := ctl.AddActor(p, &self, false)
	if err != nil {
		return "", err
	}

	pair, err := ap.GenerateKeyPair(ap.KeyTypeRSA)
	if err != nil {
		ctl.Logger.Errorf("Unable to generate key pair for application %s: %s", name, err)
	} else {
		if err = ap.AddKeyToItem(ctl.Storage, p, *pair); err != nil {
			ctl.Logger.Errorf("Error saving metadata for application %s: %s", name, err)
		}
	}

	if pw != nil {
		err = ctl.Storage.PasswordSet(app.ID, pw)
	}

	// TODO(marius): allow for updates of the application actor with incoming parameters for Icon, Summary, samd.
	id = app.GetID().String()
	if id == "" {
		return "", errors.Newf("invalid actor saved, id is null")
	}

	// TODO(marius): add a local Client struct that implements Client and ClientSecretMatcher interfaces with bcrypt support
	//   It could even be a struct composite from an vocab.Application + secret and callback properties
	userData, _ := json.Marshal(u)
	d := osin.DefaultClient{
		Id:          id,
		Secret:      string(pw),
		RedirectUri: strings.Join(redirectUris, URISeparator),
		UserData:    userData,
	}

	return id, ctl.Storage.SaveClient(&d)
}

func (ctl *Base) Bootstrap(pw []byte, pair *ap.KeyPair) error {
	conf := ctl.Conf
	if conf.BaseURL == "" {
		// NOTE(marius): if we haven't configured the BaseURL option
		// we wait for a bootstrap of the service
		//ctl.maintenanceMode.Store(true)
		//return ctl.Pause()
		return nil
	}

	actor := ap.Self(ap.DefaultServiceIRI(conf.BaseURL), AppName)
	// NOTE(marius): Storage needs to be closed for bootstrapping
	ctl.Storage.Close()
	if err := bootstrap(ctl, &actor, ctl.Logger, pair, pw); err != nil {
		return err
	}
	if err := ctl.Storage.Open(); err != nil {
		return err
	}

	ctl.Service = actor
	ctl.ServicePrivateKey = pair.Private

	return nil
}

func CreateService(ctl *Base, self vocab.Item, pair *ap.KeyPair, pw []byte) (err error) {
	service, err := vocab.ToActor(self)
	if err != nil {
		return err
	}
	service.Published = time.Now().UTC()

	ctl.Service = *service
	service, err = ctl.AddActor(service, service, true)
	if err != nil {
		ctl.Logger.WithContext(lw.Ctx{"id": ctl.Service.ID, "err": err}).Warnf("Failed to create service actor")
		return err
	}

	storage := ctl.Storage
	c := osin.DefaultClient{Id: string(service.ID)}
	_ = storage.SaveClient(&c)

	if pw != nil {
		if err = storage.PasswordSet(service.ID, pw); err != nil {
			ctl.Logger.WithContext(lw.Ctx{"pw": mask.B(pw), "id": ctl.Service.ID, "err": err}).Warnf("Failed to set password for service actor")
			return err
		}
	}

	if pair != nil {
		if err = ap.AddKeyToItem(storage, self, *pair); err != nil {
			ctl.Logger.WithContext(lw.Ctx{"id": ctl.Service.ID, "keyType": pair.Type, "err": err}).Warnf("Failed to add key pair to service actor")
			return err
		}
	}

	col := func(iri vocab.IRI) vocab.CollectionInterface {
		return &vocab.OrderedCollection{
			ID:           iri,
			Type:         vocab.OrderedCollectionType,
			Published:    service.Published,
			AttributedTo: service.ID,
			To:           service.To,
			CC:           service.CC,
			Bto:          service.Bto,
			BCC:          service.BCC,
			Audience:     service.Audience,
		}
	}
	return vocab.OnActor(self, func(service *vocab.Actor) error {
		errs := make([]error, 0, len(service.Streams))
		for _, stream := range service.Streams {
			// NOTE(marius): create fedbox custom collections /activities, /objects, /actors
			if _, err := storage.Save(col(stream.GetID())); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	})
}
