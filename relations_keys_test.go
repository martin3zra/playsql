package playsql_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/martin3zra/playsql"
)

// Keys of different Go types on each side of a relation: a nullable (*int64)
// foreign key, an int primary key against an int64 foreign key, and a
// sql.NullInt64 foreign key. All must match by value.

type keyAuthor struct {
	ID         int        `db:"id" play:"pk,incrementing"`
	Name       string     `db:"name"`
	PostsCount int64      `db:"posts_count" play:"readonly"`
	Posts      []*keyPost `play:"hasMany,foreignKey=author_id"`
}

func (keyAuthor) TableName() string { return "key_authors" }

type keyPost struct {
	ID       int64         `db:"id" play:"pk,incrementing"`
	AuthorID *int64        `db:"author_id"`
	EditorID sql.NullInt64 `db:"editor_id"`
	Title    string        `db:"title"`
	Author   *keyAuthor    `play:"belongsTo,foreignKey=author_id"`
	Editor   *keyAuthor    `play:"belongsTo,foreignKey=editor_id"`
}

func (keyPost) TableName() string { return "key_posts" }

func setupKeys(t *testing.T) *playsql.DB {
	t.Helper()
	db, err := playsql.Open(playsql.Config{Driver: playsql.SQLite, Database: ":memory:"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	for _, s := range []string{
		`CREATE TABLE key_authors (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE TABLE key_posts (id INTEGER PRIMARY KEY, author_id INTEGER, editor_id INTEGER, title TEXT)`,
		`INSERT INTO key_authors (id, name) VALUES (1,'Ann'),(2,'Bob')`,
		`INSERT INTO key_posts (id, author_id, editor_id, title) VALUES (1,1,2,'a'),(2,1,NULL,'b'),(3,NULL,1,'orphan')`,
	} {
		if _, err := db.Exec(context.Background(), s); err != nil {
			t.Fatalf("setup %q: %v", s, err)
		}
	}
	return db
}

func TestBelongsTo_NullableAndMismatchedKeyTypes(t *testing.T) {
	db := setupKeys(t)
	var posts []keyPost
	if err := db.Model(&keyPost{}).With("Author", "Editor").OrderBy("id", playsql.Asc).Get(context.Background(), &posts); err != nil {
		t.Fatalf("get: %v", err)
	}
	if posts[0].Author == nil || posts[0].Author.Name != "Ann" || posts[1].Author == nil {
		t.Fatalf("*int64 foreign key did not match the int primary key: %+v", posts)
	}
	if posts[2].Author != nil {
		t.Fatal("NULL foreign key must load no owner")
	}
	if posts[0].Editor == nil || posts[0].Editor.Name != "Bob" || posts[1].Editor != nil || posts[2].Editor == nil {
		t.Fatalf("sql.NullInt64 foreign key matched wrongly: %+v %+v %+v", posts[0].Editor, posts[1].Editor, posts[2].Editor)
	}
}

func TestHasMany_NullableChildKey(t *testing.T) {
	db := setupKeys(t)
	var authors []keyAuthor
	if err := db.Model(&keyAuthor{}).With("Posts").OrderBy("id", playsql.Asc).Get(context.Background(), &authors); err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(authors[0].Posts) != 2 || len(authors[1].Posts) != 0 {
		t.Fatalf("posts per author = %d, %d; want 2, 0", len(authors[0].Posts), len(authors[1].Posts))
	}
}

func TestLoadCount_NullableChildKey(t *testing.T) {
	db := setupKeys(t)
	ctx := context.Background()
	var authors []keyAuthor
	if err := db.Model(&keyAuthor{}).OrderBy("id", playsql.Asc).Get(ctx, &authors); err != nil {
		t.Fatalf("get: %v", err)
	}
	if err := db.LoadCount(ctx, &authors, "Posts"); err != nil {
		t.Fatalf("load count: %v", err)
	}
	if authors[0].PostsCount != 2 || authors[1].PostsCount != 0 {
		t.Fatalf("counts = %d, %d; want 2, 0", authors[0].PostsCount, authors[1].PostsCount)
	}
}
