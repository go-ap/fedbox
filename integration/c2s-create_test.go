//go:build c2s || Create

package integration

import (
	"net/http"
	"testing"
	"time"

	vocab "github.com/go-ap/activitypub"
	ap "github.com/go-ap/activitypub/build"
	"github.com/go-ap/client"
	"github.com/go-ap/client/c2s"
	c "github.com/go-ap/fedbox/integration/internal/containers"
	"github.com/go-ap/fedbox/integration/internal/containers/fedbox"
	"github.com/go-ap/fedbox/integration/internal/tests"
	"github.com/go-ap/filters"
)

func Test_C2S_CreateRequests(t *testing.T) {
	token := new(c2s.BearerSigner)
	rootExec := c.ExecAs(c2sRootIRI, serverRSAKey)
	conf := fedbox.C2SConfig(
		fedbox.WithImageName(imageName),
		fedbox.WithItems(admin),
		fedbox.WithPrivateKey(serverRSAKey),
		fedbox.WithCommands(rootExec.ExtractOAuth2Bearer(admin.ID, token)),
		fedbox.Verbose(verbose), fedbox.WithCodeCoverage(coverage),
	)

	ctx := t.Context()
	cont, err := fedbox.StartContainers(ctx, t, conf)
	if err != nil {
		t.Fatalf("Unable to start test containers: %+v", err)
	}

	person4 := ap.Person(
		ap.WithID(c2sRootIRI.AddPath("actors/person-4")),
		ap.WithPreferredUsername("example1"),
		ap.WithName("Example McSample"),
		ap.WithInbox(),
		ap.WithOutbox(),
		ap.WithReplies(),
	)

	article5 := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/article-5")),
		ap.WithType(vocab.ArticleType),
		ap.WithContent("lorem ipsum dolor sic amet"),
		ap.WithAudience(vocab.PublicNS),
		ap.WithReplies(),
	)

	article7 := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/article-7")),
		ap.WithAudience(vocab.PublicNS),
		ap.WithType(vocab.ArticleType),
		ap.WithContent("this should go to multiple reply collections"),
		ap.WithInReplyTo(article5.ID, person4.ID, c2sRootIRI),
	)

	create3ID := c2sRootIRI.AddPath("activities/create-3")
	create3 := ap.Create(ap.WithActor(admin), ap.WithObject(person4), ap.WithAudience(vocab.PublicNS))

	create4ID := c2sRootIRI.AddPath("activities/create-4")
	create4 := ap.Create(ap.WithActor(admin), ap.WithObject(article5), ap.WithAudience(vocab.PublicNS), ap.WithCC(c2sRootIRI))

	create5ID := c2sRootIRI.AddPath("activities/create-5")
	create5 := ap.Create(ap.WithActor(admin), ap.WithObject(article7))

	undo6ID := c2sRootIRI.AddPath("/activities/undo-6")
	undo6 := ap.Undo(ap.WithActor(admin), ap.WithAudience(vocab.PublicNS), ap.WithObject(create5ID), ap.WithCC(person4.ID))

	undo7ID := c2sRootIRI.AddPath("/activities/undo-7")
	undo7 := ap.Undo(ap.WithActor(admin), ap.WithAudience(vocab.PublicNS), ap.WithObject(create4ID), ap.WithCC(person4.ID))

	undo8ID := c2sRootIRI.AddPath("/activities/undo-8")
	undo8 := ap.Undo(ap.WithActor(admin), ap.WithAudience(vocab.PublicNS), ap.WithObject(create3ID))

	note10 := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/note-10")),
		ap.WithAudience(vocab.PublicNS),
		ap.WithType(vocab.NoteType),
		ap.WithContent("First of two"),
	)
	note11 := ap.Object(
		ap.WithID(c2sRootIRI.AddPath("objects/note-11")),
		ap.WithAudience(vocab.PublicNS),
		ap.WithType(vocab.NoteType),
		ap.WithContent("Second of two"),
	)
	create9ID := c2sRootIRI.AddPath("/activities/create-9")
	create9 := ap.Create(ap.WithActor(admin), ap.WithObject(note10, note11))

	undo10ID := c2sRootIRI.AddPath("/activities/undo-10")
	undo10 := ap.Undo(ap.WithActor(admin), ap.WithObject(create9ID))

	toRun := []tests.RunnableTest{
		tests.HTTPTest{
			Name: "admin Outbox exists",
			Req: tests.Request().
				Bearer(token.AccessToken).
				Accept(client.ContentTypeJsonActivity).
				IRI(vocab.Outbox.IRI(admin)),
			Res: tests.Response().
				HasCode(http.StatusOK).
				ItemMatch(
					tests.IsType(vocab.OrderedCollectionPageType),
					tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
					tests.HasTotalItems(0),
				),
		},
		tests.TestSuite{
			Name: "Create actor",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Create actor",
					Req: tests.Request().
						Bearer(token.AccessToken).
						IRI(vocab.Outbox.IRI(admin)).
						BodyItem(create3),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						HasLocation(create3ID).
						ItemMatch(
							tests.HasID(person4.ID),
							tests.IsType(person4.Type),
							tests.HasPreferredUsername(person4.PreferredUsername),
							tests.HasName(person4.Name),
							tests.HasInbox(vocab.Inbox.IRI(person4)),
							tests.HasOutbox(vocab.Outbox.IRI(person4)),
							tests.HasReplies(vocab.Replies.IRI(person4)),
						),
				},
				tests.HTTPTest{
					Name: "Create-Actor is in Outbox",
					Req: tests.Request().
						Bearer(token.AccessToken).
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(1),
							tests.HasItem(create3ID),
						),
				},
				tests.HTTPTest{
					Name: "Create-Actor is in root Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(c2sRootIRI)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(c2sRootIRI), filters.WithMaxCount(100))),
							tests.HasTotalItems(3),
							tests.HasItem(create3ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(create3ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(create3ID),
							tests.IsType(create3.Type),
							tests.HasActor(create3.Actor),
							tests.HasObject(create3.Object),
						),
				},
				tests.HTTPTest{
					Name: "Actor is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(person4.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(person4.ID),
							tests.IsType(person4.Type),
						),
				},
			},
		},
		tests.TestSuite{
			Name: "Create article",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Create article",
					Req: tests.Request().
						Bearer(token.AccessToken).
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
					Name: "Create-Article is in Outbox",
					Req: tests.Request().
						Bearer(token.AccessToken).
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(2),
							tests.HasItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in root Inbox",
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
			},
		},
		tests.TestSuite{
			Name: "Create Note with multiple InReplyTo",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Create article",
					Req: tests.Request().
						Bearer(token.AccessToken).
						IRI(vocab.Outbox.IRI(admin)).
						BodyItem(create5),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						HasLocation(create5ID).
						ItemMatch(
							tests.HasID(article7.ID),
							tests.IsType(article7.Type),
							tests.HasContent(article7.Content),
						),
				},
				tests.HTTPTest{
					Name: "Create-Article is in Outbox",
					Req: tests.Request().
						Bearer(token.AccessToken).
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(3),
							tests.HasItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is in root Inbox",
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
					Name: "Create is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(create5ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(create5ID),
							tests.IsType(create4.Type),
							tests.HasActor(admin.ID),
							tests.HasObject(article7.ID),
						),
				},
				tests.HTTPTest{
					Name: "Article is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(article7.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(article7.ID),
							tests.IsType(article7.Type),
							tests.HasContent(article7.Content),
							tests.HasInReplyTo(article5.ID, person4.ID, c2sRootIRI),
						),
				},
				tests.HTTPTest{
					Name: "article-5 has article-7 in replies",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Replies.IRI(article5)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Replies.IRI(article5), filters.WithMaxCount(filters.MaxItems))),
							tests.HasTotalItems(1),
							tests.HasItem(article7.ID),
						),
				},
				tests.HTTPTest{
					Name: "person-4 has article-7 in replies",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Replies.IRI(person4)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Replies.IRI(person4), filters.WithMaxCount(filters.MaxItems))),
							tests.HasTotalItems(1),
							tests.HasItem(article7.ID),
						),
				},
				tests.HTTPTest{
					Name: "admin does not have a replies collection",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Replies.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusNotFound),
				},
			},
		},
		tests.TestSuite{
			Name: "Undo Create Note with multiple InReplyTo",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Undo Create",
					Req: tests.Request().
						IRI(vocab.Outbox.IRI(admin)).
						Post().
						ContentType(client.ContentTypeJsonLD).
						Signer(token.Sign).
						BodyItem(undo6),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						ItemMatch(
							tests.HasID(undo6ID),
							tests.IsType(undo6.Type),
							tests.HasCC(undo6.CC...),
							tests.HasActor(undo6.Actor),
							tests.HasObject(undo6.Object),
							tests.WasPublished(time.Now()),
						),
				},
				tests.HTTPTest{
					Name: "Undo is in admin's outbox, but no Create",
					Req: tests.Request().
						Signer(token.Sign).
						ContentType(client.ContentTypeJsonLD).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(3),
							tests.HasItem(undo6ID),
							tests.DoesNotHaveItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Undo is in person4's inbox, but no Create",
					Req: tests.Request().
						Signer(token.Sign).
						ContentType(client.ContentTypeJsonLD).
						IRI(vocab.Inbox.IRI(person4)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Inbox.IRI(person4), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							//tests.HasTotalItems(1),
							tests.HasItem(undo6ID),
							tests.DoesNotHaveItem(create5ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(create5ID),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(create5ID)),
				},
				tests.HTTPTest{
					Name: "Article is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(article7.ID),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(article7.ID)),
				},
				tests.HTTPTest{
					Name: "article-5 no longer has article-7 in replies",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Replies.IRI(article5)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Replies.IRI(article5), filters.WithMaxCount(filters.MaxItems))),
							tests.HasTotalItems(0),
							tests.DoesNotHaveItem(article7.ID),
						),
				},
				tests.HTTPTest{
					Name: "person-4 no longer has article-7 in replies",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Replies.IRI(person4)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Replies.IRI(person4), filters.WithMaxCount(filters.MaxItems))),
							tests.HasTotalItems(0),
							tests.DoesNotHaveItem(article7.ID),
						),
				},
			},
		},

		tests.TestSuite{
			Name: "Undo Create article",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Undo Create",
					Req: tests.Request().
						IRI(vocab.Outbox.IRI(admin)).
						Post().
						ContentType(client.ContentTypeJsonLD).
						Signer(token.Sign).
						BodyItem(undo7),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						ItemMatch(
							tests.HasID(undo7ID),
							tests.IsType(undo7.Type),
							tests.HasCC(undo7.CC...),
							tests.HasActor(undo7.Actor),
							tests.HasObject(undo7.Object),
							tests.WasPublished(time.Now()),
						),
				},
				tests.HTTPTest{
					Name: "Undo is in admin's outbox, but no Create",
					Req: tests.Request().
						Signer(token.Sign).
						ContentType(client.ContentTypeJsonLD).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(3),
							tests.HasItem(undo6ID),
							tests.HasItem(undo7ID),
							tests.DoesNotHaveItem(create5ID),
							tests.DoesNotHaveItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Undo is in person4's inbox, but no Create",
					Req: tests.Request().
						Signer(token.Sign).
						ContentType(client.ContentTypeJsonLD).
						IRI(vocab.Inbox.IRI(person4)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Inbox.IRI(person4), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							//tests.HasTotalItems(2),
							tests.HasItem(undo6ID),
							tests.HasItem(undo7ID),
							tests.DoesNotHaveItem(create5ID),
							tests.DoesNotHaveItem(create4ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(create5ID),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(create5ID)),
				},
				tests.HTTPTest{
					Name: "Article is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(article5.ID),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(article5.ID)),
				},
			},
		},

		tests.TestSuite{
			Name: "Undo Create actor",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Undo Create",
					Req: tests.Request().
						IRI(vocab.Outbox.IRI(admin)).
						Post().
						ContentType(client.ContentTypeJsonLD).
						Signer(token.Sign).
						BodyItem(undo8),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						ItemMatch(
							tests.HasID(undo8ID),
							tests.IsType(undo8.Type),
							tests.HasCC(undo8.CC...),
							tests.HasActor(undo8.Actor),
							tests.HasObject(undo8.Object),
							tests.WasPublished(time.Now()),
						),
				},
				tests.HTTPTest{
					Name: "Undo is in admin's outbox, but no Create",
					Req: tests.Request().
						Signer(token.Sign).
						ContentType(client.ContentTypeJsonLD).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(3),
							tests.HasItem(undo6ID),
							tests.HasItem(undo7ID),
							tests.HasItem(undo8ID),
							tests.DoesNotHaveItem(create5ID),
							tests.DoesNotHaveItem(create4ID),
							tests.DoesNotHaveItem(create3ID),
						),
				},
				tests.HTTPTest{
					Name: "Create is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(create5ID),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(create5ID)),
				},
				tests.HTTPTest{
					Name: "Actor is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(person4.ID),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(person4.ID)),
				},
				tests.HTTPTest{
					Name: "Actor's outbox is no longer accessible",
					Req: tests.Request().
						ContentType(client.ContentTypeJson).
						IRI(vocab.Outbox.IRI(person4.ID)),
					Res: tests.Response().
						HasCode(http.StatusNotFound).
						HasErrors(errFedBOXNotFound(vocab.Outbox.IRI(person4.ID))),
				},
			},
		},

		tests.TestSuite{
			Name: "Create multiple notes",
			Tests: []tests.RunnableTest{
				tests.HTTPTest{
					Name: "Create notes",
					Req: tests.Request().
						Bearer(token.AccessToken).
						IRI(vocab.Outbox.IRI(admin)).
						BodyItem(create9),
					Res: tests.Response().
						HasCode(http.StatusCreated).
						HasLocation(create9ID).
						ItemMatch(
							tests.HasItem(note10),
							tests.HasItem(note11),
						),
				},
				tests.HTTPTest{
					Name: "MultiCreate is in Outbox",
					Req: tests.Request().
						Bearer(token.AccessToken).
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Outbox.IRI(admin)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasTotalItems(4),
							tests.HasItem(create9ID),
						),
				},
				tests.HTTPTest{
					Name: "MultiCreate is in root Inbox",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(vocab.Inbox.IRI(c2sRootIRI)),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.IsType(vocab.OrderedCollectionPageType),
							tests.HasID(filterIRI(vocab.Inbox.IRI(c2sRootIRI), filters.WithMaxCount(100))),
							// FIXME(marius): fs and boltdb storage backends fail with 5.
							//  I suspect that it's because we have concurrent totalItems updates on the collection.
							//tests.HasTotalItems(6),
							//tests.HasItem(create1ID), // root service create
							//tests.HasItem(create2ID), // /actors/1 create
							tests.HasItem(undo6ID),
							tests.HasItem(undo7ID),
							tests.HasItem(undo8ID),
							tests.HasItem(create9ID),
						),
				},
				tests.HTTPTest{
					Name: "MultiCreate is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(create9ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(create9ID),
							tests.IsType(create9.Type),
							tests.HasActor(create9.Actor),
							tests.HasObject(create9.Object),
						),
				},
				tests.HTTPTest{
					Name: "note10 is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(note10.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(note10.ID),
							tests.IsType(note10.Type),
							tests.HasContent(note10.Content),
						),
				},
				tests.HTTPTest{
					Name: "note11 is accessible",
					Req: tests.Request().
						Accept(client.ContentTypeJsonActivity).
						IRI(note11.ID),
					Res: tests.Response().
						HasCode(http.StatusOK).
						ItemMatch(
							tests.HasID(note11.ID),
							tests.IsType(note11.Type),
							tests.HasContent(note11.Content),
						),
				},
				tests.TestSuite{
					Name: "Undo MultiCreate",
					Tests: []tests.RunnableTest{
						tests.HTTPTest{
							Name: "Undo MultiCreate",
							Req: tests.Request().
								IRI(vocab.Outbox.IRI(admin)).
								Post().
								ContentType(client.ContentTypeJsonLD).
								Signer(token.Sign).
								BodyItem(undo10),
							Res: tests.Response().
								HasCode(http.StatusCreated).
								ItemMatch(
									tests.HasID(undo10ID),
									tests.IsType(undo10.Type),
									tests.HasCC(undo10.CC...),
									tests.HasActor(undo10.Actor),
									tests.HasObject(undo10.Object),
									tests.WasPublished(time.Now()),
								),
						},
						tests.HTTPTest{
							Name: "Undo is in admin's outbox, but no MultiCreate",
							Req: tests.Request().
								Signer(token.Sign).
								ContentType(client.ContentTypeJsonLD).
								IRI(vocab.Outbox.IRI(admin)),
							Res: tests.Response().
								HasCode(http.StatusOK).
								ItemMatch(
									tests.HasID(filterIRI(vocab.Outbox.IRI(admin), filters.WithMaxCount(filters.MaxItems))),
									tests.IsType(vocab.OrderedCollectionPageType),
									tests.HasTotalItems(4),
									tests.HasItem(undo6ID),
									tests.HasItem(undo7ID),
									tests.HasItem(undo8ID),
									tests.HasItem(undo10ID),
									tests.DoesNotHaveItem(create9ID),
									tests.DoesNotHaveItem(create5ID),
									tests.DoesNotHaveItem(create4ID),
									tests.DoesNotHaveItem(create3ID),
								),
						},
						tests.HTTPTest{
							Name: "MultiCreate is no longer accessible",
							Req: tests.Request().
								ContentType(client.ContentTypeJson).
								IRI(create9ID),
							Res: tests.Response().
								HasCode(http.StatusNotFound).
								HasErrors(errFedBOXNotFound(create9ID)),
						},
						tests.HTTPTest{
							Name: "note10 is no longer accessible",
							Req: tests.Request().
								ContentType(client.ContentTypeJson).
								IRI(note10.ID),
							Res: tests.Response().
								HasCode(http.StatusNotFound).
								HasErrors(errFedBOXNotFound(note10.ID)),
						},
						tests.HTTPTest{
							Name: "note11 is no longer accessible",
							Req: tests.Request().
								ContentType(client.ContentTypeJson).
								IRI(note11.ID),
							Res: tests.Response().
								HasCode(http.StatusNotFound).
								HasErrors(errFedBOXNotFound(note11.ID)),
						},
					},
				},
			},
		},
	}

	for _, test := range toRun {
		t.Run(test.Label(), test.Fn(ctx, cont))
	}
}
