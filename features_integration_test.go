//go:build integration

package playsql_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/martin3zra/playsql"
)

// itLooseBook maps it_books with a nullable foreign key, so eager loading must
// match a *int64 against the author's int64 key.
type itLooseBook struct {
	ID       int64     `db:"id" play:"pk,incrementing"`
	AuthorID *int64    `db:"author_id"`
	Title    string    `db:"title"`
	Author   *itAuthor `play:"belongsTo,foreignKey=author_id"`
}

func (itLooseBook) TableName() string { return "it_books" }

type itTitledAuthor struct {
	ID     int64     `db:"id" play:"pk,incrementing"`
	Name   string    `db:"name"`
	Titles int64     `db:"titles" play:"readonly"`
	Books  []*itBook `play:"hasMany,foreignKey=author_id"`
}

func (itTitledAuthor) TableName() string { return "it_authors" }

// runFeaturesSuite covers nullable-key eager loading, OrderByRaw, aggregate
// terminals, COUNT(DISTINCT), IsUniqueViolation and chunked bulk writes on a
// live server.
func runFeaturesSuite(t *testing.T, db *playsql.DB) {
	ctx := context.Background()

	t.Run("eager_load_nullable_key", func(t *testing.T) {
		a := &itAuthor{Name: "Nullable"}
		if err := db.Insert(ctx, a); err != nil {
			t.Fatal(err)
		}
		withAuthor := &itLooseBook{AuthorID: &a.ID, Title: "owned"}
		orphan := &itLooseBook{Title: "orphan"}
		for _, b := range []*itLooseBook{withAuthor, orphan} {
			if err := db.Insert(ctx, b); err != nil {
				t.Fatal(err)
			}
		}
		defer db.Model(&itLooseBook{}).WhereIn("id", withAuthor.ID, orphan.ID).Delete(ctx)
		defer db.Model(&itAuthor{}).WhereEq("id", a.ID).Delete(ctx)

		var books []itLooseBook
		if err := db.Model(&itLooseBook{}).WhereIn("id", withAuthor.ID, orphan.ID).With("Author").
			OrderBy("id", playsql.Asc).Get(ctx, &books); err != nil {
			t.Fatal(err)
		}
		if books[0].Author == nil || books[0].Author.Name != "Nullable" || books[1].Author != nil {
			t.Fatalf("authors = %+v, %+v", books[0].Author, books[1].Author)
		}
	})

	t.Run("aggregates_and_raw_order", func(t *testing.T) {
		ids := []int64{}
		for i, name := range []string{"agg-b", "AGG-a", "agg-c"} {
			w := &itWidget{Name: name, Price: int64(10 * (i + 1))}
			if err := db.Insert(ctx, w); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, w.ID)
		}
		defer db.Model(&itWidget{}).WhereIn("id", ids).Delete(ctx)
		q := func() *playsql.Builder { return db.Model(&itWidget{}).WhereIn("id", ids) }

		if sum, err := q().OrderBy("price", playsql.Desc).Sum(ctx, "price"); err != nil || sum != 60 {
			t.Fatalf("Sum = %v, %v", sum, err)
		}
		if raw, err := q().SumRaw(ctx, "price / 10 + 1"); err != nil || raw != 9 {
			t.Fatalf("SumRaw = %v, %v", raw, err)
		}
		if avg, err := q().Avg(ctx, "price"); err != nil || avg != 20 {
			t.Fatalf("Avg = %v, %v", avg, err)
		}
		if n, err := q().OrderBy("price", playsql.Desc).Limit(1).Count(ctx); err != nil || n != 3 {
			t.Fatalf("ordered Count = %d, %v", n, err)
		}
		var ws []itWidget
		if err := q().OrderByRaw("LOWER(name) DESC").Get(ctx, &ws); err != nil {
			t.Fatal(err)
		}
		if ws[0].Name != "agg-c" || ws[2].Name != "AGG-a" {
			t.Fatalf("OrderByRaw order = %s, %s, %s", ws[0].Name, ws[1].Name, ws[2].Name)
		}
	})

	t.Run("count_distinct", func(t *testing.T) {
		a := &itAuthor{Name: "Distinct"}
		if err := db.Insert(ctx, a); err != nil {
			t.Fatal(err)
		}
		for _, title := range []string{"x", "x", "y"} {
			if err := db.Insert(ctx, &itBook{AuthorID: a.ID, Title: title}); err != nil {
				t.Fatal(err)
			}
		}
		defer db.Model(&itBook{}).WhereEq("author_id", a.ID).Delete(ctx)
		defer db.Model(&itAuthor{}).WhereEq("id", a.ID).Delete(ctx)

		var got itTitledAuthor
		if err := db.Model(&itTitledAuthor{}).WhereEq("id", a.ID).
			WithCount("Books", playsql.Distinct("title"), playsql.As("titles")).First(ctx, &got); err != nil {
			t.Fatal(err)
		}
		if got.Titles != 2 {
			t.Fatalf("distinct titles = %d, want 2", got.Titles)
		}
	})

	t.Run("is_unique_violation", func(t *testing.T) {
		p := &itPerson{Name: "Unique Subject", Age: 1}
		if err := db.Insert(ctx, p); err != nil {
			t.Fatal(err)
		}
		defer db.Model(&itPerson{}).WhereEq("id", p.ID).Delete(ctx)

		err := db.Insert(ctx, &itPerson{Name: "Unique Subject", Age: 2})
		if !playsql.IsUniqueViolation(err) {
			t.Fatalf("duplicate name not recognized: %v", err)
		}
		_, err = db.Exec(ctx, `SELECT * FROM it_no_such_table`)
		if err == nil || playsql.IsUniqueViolation(err) {
			t.Fatalf("other error reported as unique violation: %v", err)
		}
	})

	// 2500 rows: past SQL Server's 1000-row VALUES cap and its 2100-parameter
	// limit (3 and 2 columns), so every dialect must split the statement.
	t.Run("chunked_bulk_writes", func(t *testing.T) {
		const n = 2500
		rows := make([]map[string]any, n)
		for i := range rows {
			rows[i] = map[string]any{"destination_id": 9999, "name": fmt.Sprintf("f%d", i), "arrived_at": i}
		}
		defer db.Model(&itFlight{}).WhereEq("destination_id", 9999).Delete(ctx)
		if got, err := db.Model(&itFlight{}).InsertMany(ctx, rows); err != nil || got != n {
			t.Fatalf("InsertMany = %d, %v", got, err)
		}
		if c, _ := db.Model(&itFlight{}).WhereEq("destination_id", 9999).Count(ctx); c != n {
			t.Fatalf("inserted %d rows, want %d", c, n)
		}

		people := make([]map[string]any, n)
		for i := range people {
			people[i] = map[string]any{"name": fmt.Sprintf("bulk-%d", i), "age": 1}
		}
		defer db.Model(&itPerson{}).Where("name", "LIKE", "bulk-%").Delete(ctx)
		if _, err := db.Model(&itPerson{}).Upsert(ctx, people, []string{"name"}, []string{"age"}); err != nil {
			t.Fatalf("Upsert insert: %v", err)
		}
		for i := range people {
			people[i]["age"] = 2
		}
		if _, err := db.Model(&itPerson{}).Upsert(ctx, people, []string{"name"}, []string{"age"}); err != nil {
			t.Fatalf("Upsert update: %v", err)
		}
		if c, _ := db.Model(&itPerson{}).Where("name", "LIKE", "bulk-%").WhereEq("age", 2).Count(ctx); c != n {
			t.Fatalf("upserted %d rows to age 2, want %d", c, n)
		}
	})

}
