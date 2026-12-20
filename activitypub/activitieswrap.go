package ap

import (
	vocab "github.com/go-ap/activitypub"
	"github.com/go-ap/activitypub/build"
)

func wrapInActivity(p vocab.Item, author vocab.Item, typ vocab.ActivityVocabularyType) *vocab.Activity {
	return build.Activity(
		build.WithType(typ),
		build.WithTo(vocab.PublicNS),
		build.WithCC(author.GetLink(), vocab.Followers.Of(author)),
		build.WithAttributedTo(author.GetLink()),
		build.WithObject(p),
		build.WithActor(author.GetLink()),
	)
}

func WrapObjectInUpdate(p vocab.Item, author vocab.Item) *vocab.Activity {
	return wrapInActivity(p, author, vocab.UpdateType)
}

func WrapObjectInCreate(p vocab.Item, author vocab.Item) *vocab.Activity {
	return wrapInActivity(p, author, vocab.CreateType)
}
