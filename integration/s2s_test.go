//go:build s2s

package integration

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"testing"

	vocab "github.com/go-ap/activitypub"
	ap "github.com/go-ap/activitypub/build"
	"github.com/go-ap/client"
	"github.com/go-ap/client/c2s"
	c "github.com/go-ap/fedbox/integration/internal/containers"
	"github.com/go-ap/fedbox/integration/internal/containers/fedbox"
	"github.com/go-ap/fedbox/integration/internal/tests"
	"github.com/go-ap/filters"
	"golang.org/x/crypto/ed25519"
)

var (
	s2sPerson1 = ap.Person(
		ap.WithID(s2sRootIRI.AddPath("actors/person-1")),
		ap.WithPreferredUsername("jdoe"),
		ap.WithName("John Doe"),
		ap.WithAudience(vocab.PublicNS),
		ap.WithPublished(MockDate),
		ap.WithInbox(),
		ap.WithOutbox(),
		ap.WithFollowing(),
		ap.WithFollowers(),
		ap.WithLiked(),
		ap.WithLikes(),
		ap.WithShares(),
		ap.WithReplies(),
		ap.WithSharedInbox(vocab.Inbox.IRI(s2sRootIRI)),
	)

	s2sPerson3 = ap.Person(
		ap.WithID(s2sRootIRI.AddPath("actors/person-3")),
		ap.WithPreferredUsername("alice"),
		ap.WithContent("lorem ipsum dolor sic amet"),
		ap.WithAudience(vocab.PublicNS),
		ap.WithPublished(MockDate),
		ap.WithInbox(),
		ap.WithOutbox(),
		ap.WithFollowing(),
		ap.WithFollowers(),
		ap.WithShares(),
		ap.WithSharedInbox(vocab.Inbox.IRI(s2sRootIRI)),
	)
)

func Test_S2S_SharedInbox(t *testing.T) {
	s2sPrvKey, _ := rsa.GenerateKey(rand.Reader, 1024)
	s2sAdmin := ap.Person(
		ap.WithID(vocab.CollectionPath("actors/1").IRI(s2sRootIRI)),
		ap.WithPreferredUsername("admin"),
		ap.WithInbox(),
	)

	adminTok := new(c2s.BearerSigner)
	rootExec := c.ExecAs(c2sRootIRI, serverRSAKey)
	c2sConf := fedbox.C2SConfig(
		fedbox.WithImageName(imageName),
		fedbox.WithPrivateKey(serverRSAKey),
		fedbox.WithItems(tagAdmin, admin),
		fedbox.WithCommands(rootExec.ExtractOAuth2Bearer(admin.ID, adminTok)),
	)

	// NOTE(marius): s2sAdmin does not have a shared inbox, while s2sPerson1 and s2sPerson3 do
	s2sConf := fedbox.S2SConfig(
		fedbox.WithImageName(imageName),
		fedbox.WithPrivateKey(s2sPrvKey),
		fedbox.WithItems(s2sAdmin, s2sPerson1, s2sPerson3),
	)

	cont, err := fedbox.StartContainers(t.Context(), t, c2sConf, s2sConf)
	if err != nil {
		t.Fatalf("Error: %s", err)
	}

	article5 := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/article-5")),
		ap.WithType(vocab.ArticleType),
		ap.WithContent("lorem ipsum dolor sic amet"),
		ap.WithAudience(vocab.PublicNS),
		ap.WithReplies(),
	)
	create4ID := c2sRootIRI.AddPath("activities/create-4")
	create4 := ap.Create(
		ap.WithActor(admin),
		ap.WithObject(article5),
		// NOTE(marius): make sure we dispatch to the sharedInbox of s2sPerson1 and s2sPerson3
		//  which is the s2sRootIRI
		ap.WithTo(s2sRootIRI),
	)

	note6 := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/article-6")),
		ap.WithType(vocab.NoteType),
		ap.WithContent("lorem ipsum dolor sic amet"),
		ap.WithAudience(vocab.PublicNS),
		ap.WithReplies(),
	)
	create5ID := c2sRootIRI.AddPath("activities/create-5")
	create5 := ap.Create(
		ap.WithActor(admin),
		ap.WithObject(note6),
		// NOTE(marius): we add only _one_ actor with sharedInbox
		ap.WithTo(s2sPerson1.ID),
	)

	toRun := []tests.RunnableTest{
		tests.TestSuite{
			Name: "pre-checks",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "first instance admin exists",
					Req: tests.Request().
						IRI(admin.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(admin.ID),
							tests.IsType(admin.Type),
							tests.HasInbox(vocab.Inbox.IRI(admin)),
							tests.HasOutbox(vocab.Outbox.IRI(admin)),
						),
				},
				tests.HTTPTest{
					Name: "second instance admin exists, and does not have a sharedInbox",
					Req: tests.Request().
						IRI(s2sAdmin.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(s2sAdmin.ID),
							tests.IsType(s2sAdmin.Type),
							tests.HasInbox(vocab.Inbox.IRI(s2sAdmin)),
							tests.HasOutbox(vocab.Outbox.IRI(s2sAdmin)),
							// NOTE(marius): this is nil - so it succeeds
							tests.HasSharedInbox(nil),
						),
				},
				tests.HTTPTest{
					Name: "second instance person1 exists, and has sharedInbox",
					Req: tests.Request().
						IRI(s2sPerson1.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(s2sPerson1.ID),
							tests.IsType(s2sPerson1.Type),
							tests.HasInbox(vocab.Inbox.IRI(s2sPerson1)),
							tests.HasOutbox(vocab.Outbox.IRI(s2sPerson1)),
							tests.HasSharedInbox(s2sPerson1.Endpoints.SharedInbox),
						),
				},
				tests.HTTPTest{
					Name: "second instance person3 exists, and has sharedInbox",
					Req: tests.Request().
						IRI(s2sPerson3.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(s2sPerson3.ID),
							tests.IsType(s2sPerson3.Type),
							tests.HasInbox(vocab.Inbox.IRI(s2sPerson3)),
							tests.HasOutbox(vocab.Outbox.IRI(s2sPerson3)),
							tests.HasSharedInbox(s2sPerson3.Endpoints.SharedInbox),
						),
				},
			},
		},

		tests.TestSuite{
			Name: "Create directly to sharedInbox",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Create article",
					Req: tests.Request().
						Bearer(adminTok.AccessToken).
						IRI(vocab.Outbox.IRI(admin)).
						BodyItem(create4),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						HasLocation(create4ID).
						ItemMatch(
							tests.HasID(article5.ID),
							tests.IsType(article5.Type),
							tests.HasContent(article5.Content),
							tests.HasReplies(vocab.Replies.IRI(article5)),
						),
				},
				tests.HTTPTest{
					Name: "Create is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(create4ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(create4ID),
							tests.IsType(create4.Type),
							tests.HasActor(create4.Actor),
							tests.HasObject(create4.Object),
						),
				},
				tests.HTTPTest{
					Name: "Article is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(article5.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(article5.ID),
							tests.IsType(article5.Type),
							tests.HasContent(article5.Content),
						),
				},
				tests.HTTPTest{
					Name: "Create is in first instance's admin Outbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(1),
							tests.HasItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in first instance's root Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(c2sRootIRI)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(c2sRootIRI), filters.WithMaxCount(100))),
							tests.HasTotalItems(4),
							tests.HasItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in second instance's root Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sRootIRI)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sRootIRI), filters.WithMaxCount(100))),
							tests.HasTotalItems(5),
							tests.HasItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is NOT in second instance's admin Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sAdmin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sAdmin), filters.WithMaxCount(100))),
							tests.HasTotalItems(0),
							tests.DoesNotHaveItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in second instance's s2sPerson1 Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sPerson1.ID)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sPerson1), filters.WithMaxCount(100))),
							tests.HasTotalItems(3),
							tests.HasItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in second instance's s2sPerson3 Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sPerson3.ID)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sPerson3), filters.WithMaxCount(100))),
							tests.HasTotalItems(2),
							tests.HasItem(create4ID),
						),
				},
			},
		},

		tests.TestSuite{
			Name: "Create to actor that uses sharedInbox",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Create note",
					Req: tests.Request().
						Bearer(adminTok.AccessToken).
						IRI(vocab.Outbox.IRI(admin)).
						BodyItem(create5),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						HasLocation(create5ID).
						ItemMatch(
							tests.HasID(note6.ID),
							tests.IsType(note6.Type),
							tests.HasContent(note6.Content),
							tests.HasReplies(vocab.Replies.IRI(note6)),
						),
				},
				tests.HTTPTest{
					Name: "Create is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(create5ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(create5ID),
							tests.IsType(create5.Type),
							tests.HasActor(create5.Actor),
							tests.HasObject(create5.Object),
						),
				},
				tests.HTTPTest{
					Name: "Note is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(note6.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(note6.ID),
							tests.IsType(note6.Type),
							tests.HasContent(note6.Content),
						),
				},
				tests.HTTPTest{
					Name: "Create is in first instance's admin Outbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(2),
							tests.HasItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in first instance's root Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(c2sRootIRI)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(c2sRootIRI), filters.WithMaxCount(100))),
							tests.HasTotalItems(5),
							tests.HasItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in second instance's root Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sRootIRI)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sRootIRI), filters.WithMaxCount(100))),
							tests.HasTotalItems(6),
							tests.HasItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is NOT in second instance's admin Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sAdmin.ID)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sAdmin), filters.WithMaxCount(100))),
							tests.HasTotalItems(0),
							tests.DoesNotHaveItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in second instance's s2sPerson1 Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sPerson1)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sPerson1), filters.WithMaxCount(100))),
							tests.HasTotalItems(4),
							tests.HasItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in second instance's s2sPerson3 Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(s2sPerson3)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(s2sPerson3), filters.WithMaxCount(100))),
							tests.HasTotalItems(3),
							tests.HasItem(create5ID),
						),
				},
			},
		},
	}

	for _, test := range toRun {
		t.Run(test.Label(), test.Fn(t.Context(), cont))
	}
}

func Test_S2SRequests(t *testing.T) {
	_, c2sPrvKey, _ := ed25519.GenerateKey(rand.Reader)
	c2sTagAdmin := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/0")),
		ap.WithName("#sysop"),
	)
	c2sAdmin := ap.Person(
		ap.WithID(c2sRootIRI.AddPath("actors/1")),
		ap.WithPreferredUsername("admin"), ap.WithTag(c2sTagAdmin),
		ap.WithInbox(),
		ap.WithOutbox(),
	)

	s2sPrvKey, _ := rsa.GenerateKey(rand.Reader, 1024)
	s2sTagAdmin := ap.Object(
		ap.WithID(s2sRootIRI.AddPath("objects/0")),
		ap.WithName("#sysop"),
	)
	s2sAdmin := ap.Person(
		ap.WithID(vocab.CollectionPath("actors/1").IRI(s2sRootIRI)),
		ap.WithPreferredUsername("admin"),
		ap.WithTag(s2sTagAdmin),
	)

	c2sConf := fedbox.C2SConfig(
		fedbox.WithImageName(imageName),
		fedbox.WithItems(c2sTagAdmin, c2sAdmin),
		fedbox.WithPrivateKey(c2sPrvKey),
		fedbox.Verbose(verbose), fedbox.WithCodeCoverage(coverage),
	)
	s2sConf := fedbox.C2SConfig(
		fedbox.WithImageName(imageName),
		fedbox.WithItems(s2sTagAdmin, s2sAdmin),
		fedbox.WithPrivateKey(s2sPrvKey),
		fedbox.Verbose(verbose), fedbox.WithCodeCoverage(coverage),
	)

	cont, err := fedbox.StartContainers(t.Context(), t, c2sConf, s2sConf)
	if err != nil {
		t.Fatalf("Error: %s", err)
	}

	token := new(c2s.BearerSigner)
	toRun := []tests.RunnableTest{
		tests.CommandTest{
			Name: "GenKeys admin",
			Host: string(c2sRootIRI),
			Cmd: c.SSHCmd{
				Cmd:  []string{"accounts", "gen-keys"},
				User: string(c2sRootIRI),
				Key:  c2sPrvKey,
			},
			IO: tests.WithTests(tests.EndOK),
		},
		tests.CommandTest{
			Name: "Gen OAuth2 bearer",
			Host: string(c2sRootIRI),
			Cmd: c.SSHCmd{
				Cmd:  []string{"oauth", "token", "add", string(c2sAdmin.ID)},
				User: string(c2sRootIRI),
				Key:  c2sPrvKey,
			},
			IO: tests.WithTests(tests.GetToken(token), tests.EndOK),
		},
		tests.TestSuite{
			Name: "Create Note",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Simple note",
					Req: tests.Request().IRI(vocab.Outbox.IRI(c2sAdmin)).
						Post().
						Signer(token.Sign).
						BodyItem(ap.Create(
							ap.WithActor(c2sAdmin),
							ap.WithAudience(vocab.PublicNS),
							ap.WithObject(ap.Note(ap.WithTo(s2sAdmin.ID), ap.WithContent("Lorem Ipsum"))),
						)),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						ItemMatch(
							tests.IsType(vocab.NoteType),
							tests.HasContent(vocab.DefaultLangValue("Lorem Ipsum")),
						),
				},
			},
		},
	}

	for _, test := range toRun {
		t.Run(test.Label(), test.Fn(t.Context(), cont))
	}
}
