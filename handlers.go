package fedbox

import (
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"git.sr.ht/~mariusor/lw"
	vocab "github.com/go-ap/activitypub"
	"github.com/go-ap/auth"
	"github.com/go-ap/cache"
	"github.com/go-ap/client"
	"github.com/go-ap/errors"
	"github.com/go-ap/filters"
	"github.com/go-ap/processing"
)

type pathTyper struct{}

var validCollections = append(filters.FedBOXCollections, vocab.ActivityPubCollections...)

func (d pathTyper) Type(r *http.Request) vocab.CollectionPath {
	col := vocab.Unknown
	if r.URL == nil || len(r.URL.Path) == 0 {
		return col
	}
	if filepath.Clean(r.URL.Path) != r.URL.Path {
		return col
	}
	pathElements := strings.Split(strings.TrimLeft(r.URL.Path, "/"), "/")
	for _, pathElement := range slices.Backward(pathElements) {
		piece := vocab.CollectionPath(strings.ToLower(pathElement))
		if validCollections.Contains(piece) {
			col = piece
			break
		}
	}
	return col
}

func reqIRI(r http.Request, secure bool) vocab.IRI {
	scheme := "http"
	if secure || r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if forwardedHost := r.Header.Get("X-Forwarded-Host"); forwardedHost != "" {
		host = forwardedHost
	}
	u := url.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     r.URL.Path,
		RawPath:  r.URL.RawPath,
		RawQuery: r.URL.RawQuery,
	}
	if u.Path == "/" {
		u.Path = ""
	}
	return vocab.IRI(u.String())
}

func FedBOXClient(fb *FedBOX) *client.C {
	return ActorClient(fb.Base, fb.Service.ID)
}

func (fb *FedBOX) actorFromRequestWithClient(r *http.Request, cl *client.C, receivedIn vocab.IRI) vocab.Actor {
	// NOTE(marius): if the Storage is nil, we can still use the remote client in the load function
	l := fb.Logger.WithContext(lw.Ctx{"log": "auth"})

	initFns := []auth.InitFn{
		auth.WithClient(cl),
		auth.WithLogger(l),
	}

	// NOTE(marius): before trying to find the actor corresponding to the request authorization
	//  we try to see if the Host header matches our FedBOX service, or it's been mangled by proxies.
	if fb.Conf.Hostname != r.Host {
		if forwardedHost := r.Header.Get("X-Forwarded-Host"); fb.Service.ID.Equal(vocab.IRI(forwardedHost)) {
			r.Host = forwardedHost
		}
	}
	var ar actorVerifier
	switch {
	case r.Method == http.MethodPost && processing.IsInbox(receivedIn):
		initFns = append(initFns, auth.WithStorage(fb.Storage))
		ar = auth.HTTPSignature(initFns...)
	case r.Method == http.MethodPost && processing.IsOutbox(receivedIn):
		initFns = append(initFns, auth.WithOAuth2Storage(fb.Storage))
		ar = auth.OAuth2(initFns...)
	case IsProxyURL(receivedIn):
		initFns = append(initFns, auth.WithOAuth2Storage(fb.Storage))
		ar = auth.OAuth2(initFns...)
	default:
		initFns = append(initFns, auth.WithStorage(fb.Storage), auth.WithOAuth2Storage(fb.Storage))
		ar = auth.Verifier(initFns...)
	}

	var actor *vocab.Actor
	maybeActor, err := ar.Verify(r)
	if err != nil {
		if fb.Conf.Env.IsTest() {
			if actorID, exists := strings.CutPrefix(r.Header.Get("Signature"), "keyId=\""); exists {
				actorID = strings.TrimSuffix(actorID, "\"")
				actor = &vocab.Actor{ID: vocab.IRI(actorID)}
			}
		}
		fb.Logger.WithContext(lw.Ctx{"err": err.Error()}).Errorf("unable to load an authorized Actor from request")
	}
	actor, err = vocab.ToActor(maybeActor)

	return *actor
}

var pathNotFound = func(r *http.Request) error {
	return errors.NotFoundf("%s not found", r.URL.Path)
}

func colIRI(r http.Request, secure bool) (vocab.IRI, filters.Checks) {
	scheme := "http"
	if secure || r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if forwardedHost := r.Header.Get("X-Forwarded-Host"); forwardedHost != "" {
		host = forwardedHost
	}
	u := url.URL{
		Scheme:  scheme,
		Host:    host,
		Path:    r.URL.Path,
		RawPath: r.URL.RawPath,
	}
	if u.Path == "/" {
		u.Path = ""
	}
	iri := vocab.IRI(u.String())
	fil := filters.FromValues(r.URL.Query())
	return iri, fil
}

var errNotModified = errors.NotModified("from cache")

// HandleCollection serves content from the generic collection end-points
// that return ActivityPub objects or activities
func HandleCollection(fb *FedBOX) processing.CollectionHandlerFn {
	if fb == nil || fb.Storage == nil {
		return outOfOrderCollectionHandler
	}
	return func(typ vocab.CollectionPath, r *http.Request) (vocab.CollectionInterface, error) {
		if typ == vocab.Unknown {
			return nil, pathNotFound(r)
		}
		if !filters.ValidCollection(typ) && !filters.HiddenCollections.Contains(typ) {
			return nil, pathNotFound(r)
		}

		iri, fil := colIRI(*r, fb.Conf.Secure)
		// NOTE(marius): this is the main collection page, let's redirect to its first page.
		//
		// This would avoid clients having to parse the first page twice when
		// iterating through a collection:
		// * once the main collection page (which doesn't have a Next property, but just First)
		// * the second as the first page of the collection (which has a link to the Next page)
		if filters.MaxCountCheck(fil...) == nil {
			u := r.URL
			q := u.Query()
			maps.Copy(q, filters.FirstPage())
			u.RawQuery = q.Encode()
			return nil, errors.SeeOther(u.String())
		}

		authorized := fb.actorFromRequestWithClient(r, FedBOXClient(fb), iri)

		maybeObject, maybeCol := vocab.Split(iri)
		// NOTE(marius): hardcode the fact that only a hidden collection's owner can view it
		if filters.HiddenCollections.Contains(typ) && !authorized.ID.Equal(maybeObject) {
			return nil, pathNotFound(r)
		}

		// NOTE(marius): we try a preliminary check if the current collection belongs to an object
		// that has blocked the authorized actor
		if !vocab.PublicNS.Equal(authorized.ID) && fb.checkIfBlocked(maybeObject)(authorized) {
			return nil, pathNotFound(r)
		}

		cacheKey := CacheKey(fb, authorized, *r)

		collection := fb.caches.Load(cacheKey)
		fromCache := !vocab.IsNil(collection)

		var err error
		if !fromCache {
			repo := fb.Storage

			// NOTE(marius): for deleted objects, their collections should also be not found
			//   We do this despite having the collections removed in the processing module
			if colOwner, err := repo.Load(maybeObject.GetLink()); err != nil {
				if errors.IsNotFound(err) {
					return nil, pathNotFound(r)
				}
			} else {
				if vocab.TombstoneType.Match(colOwner.GetType()) {
					return nil, pathNotFound(r)
				}
			}

			// NOTE(marius): I want a way to make that the owner of a collection would automatically
			//  be authorized for all objects inside _even_ when they don't appear in the recipients list.
			//
			// Until that behaviour can be added to the filters module: https://todo.sr.ht/~mariusor/go-activitypub/433
			// we can remove the authorization check if actor extracted from the authorization header
			// matches the owner of the collection.
			if maybeCol != vocab.Unknown && !authorized.ID.Equal(maybeObject) {
				fil = append(fil, filters.Authorized(authorized.ID))
			}

			if collection, err = repo.Load(iri, fil...); err != nil {
				fb.Logger.WithContext(lw.Ctx{"iri": iri, "err": err}).Warnf("unable to load collection")
				return nil, pathNotFound(r)
			}
		}
		if vocab.IsNil(collection) || !vocab.IsCollection(collection) {
			return nil, pathNotFound(r)
		}

		// NOTE(marius): check if the attributedTo actor of the collection has blocked the authorized actor
		if fb.checkIfBlocked(collection)(authorized) {
			return nil, pathNotFound(r)
		}

		_ = vocab.OnObject(collection, func(ob *vocab.Object) error {
			ob.ID = reqIRI(*r, fb.Conf.Secure)
			return nil
		})

		col, ok := collection.(vocab.CollectionInterface)
		if !ok {
			return nil, pathNotFound(r)
		}

		vocab.CleanRecipients(col)
		for _, ob := range col.Collection() {
			// Remove bcc and bto
			vocab.CleanRecipients(ob)
		}

		if !fromCache {
			fb.caches.Store(cacheKey, col)
		} else {
			// NOTE(marius): signal the [processing.CollectionHandlerFn]
			// that the collection was loaded from cache.
			err = errNotModified
		}

		return col, err
	}
}

func validContentType(c string) bool {
	if c == client.ContentTypeJsonActivity || c == client.ContentTypeJsonLD {
		return true
	}

	return false
}

var validActivityCollections = vocab.CollectionPaths{vocab.Outbox, vocab.Inbox}

func validActivityCollection(r *http.Request) bool {
	return validActivityCollections.Contains(processing.Typer.Type(r))
}

func ValidateActivityRequest(r *http.Request) (bool, error) {
	contType := r.Header.Get("Content-Type")
	if r.Method != http.MethodPost {
		return false, errors.MethodNotAllowedf("invalid HTTP method")
	}
	if !validContentType(contType) {
		return false, errors.BadRequestf("invalid content type")
	}
	if !validActivityCollection(r) {
		return false, errors.NotFoundf("invalid collection")
	}

	return true, nil
}

// CacheKey generates a unique vocab.IRI hash based on its authenticated user and other parameters
func CacheKey(fb *FedBOX, auth vocab.Actor, r http.Request) vocab.IRI {
	u := r.URL
	if !auth.ID.Equal(vocab.PublicNS) {
		u.User = url.User(filepath.Base(auth.ID.String()))
	}
	r.URL = u
	return reqIRI(r, fb.Conf.Secure)
}

// HandleActivity handles POST requests to an ActivityPub actor's inbox/outbox, based on the CollectionType
func HandleActivity(fb *FedBOX) processing.ActivityHandlerFn {
	if fb == nil || fb.Storage == nil {
		return outOfOrderActivityHandler
	}

	return func(receivedIn vocab.IRI, r *http.Request) (vocab.Item, int, error) {
		var it vocab.Item

		if ok, err := ValidateActivityRequest(r); !ok {
			fb.errFn("failed request validation: %+s", err)
			return it, errors.HttpStatus(err), err
		}
		defer r.Body.Close()

		body, err := io.ReadAll(r.Body)
		if err != nil {
			fb.errFn("failed loading body: %+s", err)
			return it, http.StatusBadRequest, errors.NewBadRequest(err, "unable to read request body")
		}

		if it, err = vocab.UnmarshalJSON(body); err != nil {
			fb.errFn("failed unmarshalling jsonld body: %+s", err)
			return it, http.StatusInternalServerError, errors.NewBadRequest(err, "unable to unmarshal JSON request")
		}
		if vocab.IsNil(it) {
			return it, http.StatusInternalServerError, errors.NewBadRequest(err, "unable to unmarshal JSON request")
		}

		cl := FedBOXClient(fb)
		// NOTE(marius): we need to load hte authorized actor _before_ we read the request body.
		//  This allows the httpSignatures verifier to replace it if it needs the value for computing a digest.
		authorized := fb.actorFromRequestWithClient(r, cl, receivedIn)
		if authorized.ID.Equal(vocab.PublicNS) {
			return it, http.StatusUnauthorized, errors.Unauthorizedf("authorized Actor is invalid")
		}

		maybeActor, maybeCol := (vocab.CollectionPaths{vocab.Inbox, vocab.Outbox}).Split(receivedIn)
		if fb.checkIfBlocked(maybeActor)(authorized) {
			return nil, http.StatusNotFound, pathNotFound(r)
		}

		if processing.IsOutbox(receivedIn) {
			cl = ActorClient(fb.Base, authorized)
		} else if maybeCol == vocab.Inbox {
			cl = ActorClient(fb.Base, maybeActor)
		}

		baseIRI := vocab.IRI(fb.Conf.BaseURL)
		initFns := make([]processing.OptionFn, 0)
		initFns = append(initFns,
			processing.WithIRI(baseIRI, InternalIRI),
			processing.WithClient(cl),
			processing.WithStorage(fb.Storage),
			processing.WithLogger(fb.Logger.WithContext(lw.Ctx{"log": "processing"})),
			processing.WithIDGenerator(GenerateID(baseIRI)),
		)
		if fb.keyGenerator != nil {
			initFns = append(initFns, processing.WithActorKeyGenerator(fb.keyGenerator))
		}
		if fb.Conf.Env.IsTest() {
			initFns = append(initFns, processing.WithSynchronousProcessing)
		}
		processor := processing.New(initFns...)
		if err != nil {
			fb.errFn("failed initializing the Activity processor: %+s", err)
			return it, http.StatusInternalServerError, errors.Annotatef(err, "unable to initialize processor")
		}

		typ := it.GetType()
		if it, err = processor.ProcessActivity(it, authorized, receivedIn); err != nil {
			fb.errFn("failed processing activity: %+s", err)
			return it, errors.HttpStatus(err), errors.Annotatef(err, "Unable to save activity %s to %s", typ, receivedIn)
		}
		_ = vocab.OnActivity(it, func(act *vocab.Activity) error {
			if err = cache.ActivityPurge(fb.caches, act, receivedIn); err != nil {
				fb.Logger.WithContext(lw.Ctx{"err": err}).Debugf("unable to purge cache")
			}
			if !vocab.ActorTypes.Match(act.Object.GetType()) {
				return nil
			}
			return vocab.OnActor(act.Object, func(actor *vocab.Actor) error {
				// NOTE(marius): now that we have a valid actor with a valid ID, we can
				//  update it with an Outbox and Endpoints, if they're missing
				oauth := actor.ID.AddPath("oauth")
				proxyURL := fb.Service.ID.AddPath("proxyUrl")
				if vocab.IsNil(actor.Outbox) {
					actor.Outbox = vocab.Outbox.IRI(actor.ID)
				}
				actor.Endpoints = &vocab.Endpoints{
					OauthAuthorizationEndpoint: oauth.AddPath("authorize"),
					OauthTokenEndpoint:         oauth.AddPath("token"),
					ProxyURL:                   proxyURL,
					SharedInbox:                vocab.Inbox.IRI(fb.Service),
				}
				if err = processor.CreateCollectionsForObject(actor); err != nil {
					fb.Logger.WithContext(lw.Ctx{"err": err}).Warnf("unable save collections for actor")
				}
				if _, err = fb.Storage.Save(actor); err != nil {
					fb.Logger.WithContext(lw.Ctx{"err": err}).Warnf("unable to update actor")
				}

				return nil
			})
			return nil
		})

		status := http.StatusCreated
		if vocab.DeleteType.Match(it.GetType()) {
			status = http.StatusGone
		}

		return it, status, nil
	}
}

func (fb *FedBOX) accumAuthors(it vocab.Item) vocab.ItemCollection {
	authors := make(vocab.ItemCollection, 0)
	_ = vocab.OnActivity(it, func(activity *vocab.Activity) error {
		return vocab.OnItem(activity.Actor, func(act vocab.Item) error {
			return authors.Append(act)
		})
	})
	_ = vocab.OnObject(it, func(ob *vocab.Object) error {
		return vocab.OnItem(ob.AttributedTo, func(act vocab.Item) error {
			return authors.Append(act)
		})
	})
	_ = vocab.OnActor(it, func(ob *vocab.Actor) error {
		return authors.Append(ob.ID)
	})

	if vocab.IsIRI(it) {
		authors.Append(it.GetLink())
	}

	return authors
}

func (fb *FedBOX) checkIfBlocked(it vocab.Item) func(vocab.Item) bool {
	authors := fb.accumAuthors(it)

	allBlocked := make(vocab.IRIs, 0, len(authors))
	for _, auth := range authors {
		blocked, _ := fb.Storage.Load(processing.BlockedCollection.IRI(auth))
		_ = vocab.OnCollectionIntf(blocked, func(col vocab.CollectionInterface) error {
			return allBlocked.Append(col.Collection()...)
		})
	}

	if len(allBlocked) == 0 {
		return func(_ vocab.Item) bool {
			return false
		}
	}
	return func(item vocab.Item) bool {
		return allBlocked.Contains(item)
	}
}

// HandleItem serves content from the following, followers, liked, and likes end-points
// that returns a single ActivityPub object
func HandleItem(fb *FedBOX) processing.ItemHandlerFn {
	if fb == nil || fb.Storage == nil {
		return outOfOrderItemHandler
	}
	return func(r *http.Request) (vocab.Item, error) {
		iri := reqIRI(*r, fb.Conf.Secure)

		authorized := fb.actorFromRequestWithClient(r, ActorClient(fb.Base, vocab.PublicNS), iri)
		cacheKey := CacheKey(fb, authorized, *r)

		it := fb.caches.Load(cacheKey)
		fromCache := !vocab.IsNil(it)

		var err error
		if !fromCache {
			repo := fb.Storage
			f := filters.Authorized(authorized.ID)

			it, err = repo.Load(iri, f)
			if err != nil || vocab.IsNil(it) {
				if !(iri.Equal(vocab.IRI(fb.Conf.BaseURL)) && errors.IsNotFound(err)) {
					return nil, pathNotFound(r)
				}
				fb.createRootService()
				it = fb.Service
				err = nil
			}
		}
		if vocab.IsItemCollection(it) {
			err = vocab.OnCollectionIntf(it, func(col vocab.CollectionInterface) error {
				if col.Count() == 0 {
					return pathNotFound(r)
				}

				if col.Count() > 1 {
					return errors.Conflictf("Too many %s found", r.URL.Path)
				}
				it = col.Collection().First()
				return nil
			})
			if err != nil {
				return nil, err
			}
		}

		// NOTE(marius): check if the authors or the actor itself has blocked the authorized actor
		if fb.checkIfBlocked(it)(authorized) {
			return nil, pathNotFound(r)
		}

		if !fromCache {
			fb.caches.Store(cacheKey, it)
		} else {
			// NOTE(marius): signal the [processing.CollectionHandlerFn]
			// that the collection was loaded from cache.
			err = errNotModified
		}

		// Remove bcc and bto
		return vocab.CleanRecipients(it), err
	}
}

// ProxyURL
// Endpoint URI so this actor's clients may access remote ActivityStreams objects which require authentication to access.
// To use this endpoint, the client posts an x-www-form-urlencoded id parameter with the value being the id of the
// requested ActivityStreams object.
//
// https://www.w3.org/TR/activitypub/#proxyUrl
func ProxyURL(fb *FedBOX) http.Handler {
	if fb == nil || fb.Storage == nil {
		return processing.ItemHandlerFn(outOfOrderItemHandler)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			errors.HandleError(errors.UnsupportedMediaTypef("content type is not supported by the proxy")).ServeHTTP(w, r)
			return
		}
		id := r.FormValue("id")
		if id == "" {
			errors.HandleError(errors.NotFoundf(`invalid 'id' value for proxy retrieval`)).ServeHTTP(w, r)
			return
		}

		// NOTE(marius): if we can load a valid actor from the request, we use it for fetching the/
		// remote resource pointed at by "id"
		authorized := fb.actorFromRequestWithClient(r, ActorClient(fb.Base, vocab.PublicNS), vocab.IRI(id))
		cl := client.HTTPClient(ActorClient(fb.Base, authorized))
		res, err := cl.Get(id)
		if err != nil {
			errors.HandleError(errors.NotFoundf(`invalid 'id' value for proxy retrieval`)).ServeHTTP(w, r)
			return
		}
		defer res.Body.Close()

		lCtx := lw.Ctx{"iri": id, "actor": authorized.ID}
		ll := fb.Logger.WithContext(lCtx, lw.Ctx{"status": res.Status})
		logFn := ll.Infof
		if res.StatusCode > http.StatusOK {
			logFn = ll.Warnf
		}
		logFn("request proxied")

		for k, v := range res.Header {
			for _, vv := range v {
				w.Header().Set(k, vv)
			}
		}

		w.WriteHeader(res.StatusCode)
		if _, err = io.Copy(w, res.Body); err != nil {
			ll.WithContext(lw.Ctx{"err": err}).Warnf("unable to passthrough the response body")
		}
	})
}
