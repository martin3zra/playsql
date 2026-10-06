package playsql_test

import (
	"context"
	"strings"
	"testing"

	"github.com/martin3zra/playsql"
)

func TestWhereIn_Slice(t *testing.T) {
	db := setup(t)

	var users []User
	// single-slice form
	err := db.Model(&User{}).WhereIn("id", []int64{1, 3}).Get(context.Background(), &users)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("want 2, got %d", len(users))
	}
}

func TestWhereIn_Variadic(t *testing.T) {
	db := setup(t)

	var users []User
	err := db.Model(&User{}).WhereIn("id", 2).Get(context.Background(), &users)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(users) != 1 || users[0].Name != "Bob" {
		t.Fatalf("want only Bob, got %+v", users)
	}
}

func TestWhereBetween(t *testing.T) {
	db := setup(t)

	var users []User
	err := db.Model(&User{}).WhereBetween("age", 26, 31).Get(context.Background(), &users)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// Jane(30) and Ann(30) are in [26,31]; Bob(25) is not.
	if len(users) != 2 {
		t.Fatalf("want 2 in [26,31], got %d: %+v", len(users), users)
	}
}

func TestNestedGroup_Integration(t *testing.T) {
	db := setup(t)

	// age = 30 AND ( name = 'Jane' OR name = 'Ann' ) -> Jane, Ann
	var users []User
	err := db.Model(&User{}).
		WhereEq("age", int64(30)).
		WhereGroup(func(q *playsql.Builder) {
			q.WhereEq("name", "Jane").OrWhere("name", "=", "Ann")
		}).
		Get(context.Background(), &users)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("want 2, got %d: %+v", len(users), users)
	}
}

func TestEmptyIn_Integration(t *testing.T) {
	db := setup(t)

	var users []User
	err := db.Model(&User{}).WhereIn("id").Get(context.Background(), &users)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("empty IN should match nothing, got %d", len(users))
	}
}

func TestOrWhereNull(t *testing.T) {
	db := setup(t)
	ctx := context.Background()
	if _, err := db.Exec(ctx, `UPDATE users SET age = NULL WHERE id = 2`); err != nil {
		t.Fatal(err)
	}

	n, err := db.Model(&User{}).WhereEq("name", "Jane").OrWhereNull("age").Count(ctx)
	if err != nil || n != 2 {
		t.Fatalf("Jane OR age IS NULL = %d, %v; want 2", n, err)
	}
	n, err = playsql.Query[User](db).WhereEq("name", "Bob").OrWhereNotNull("age").Count(ctx)
	if err != nil || n != 3 {
		t.Fatalf("Bob OR age IS NOT NULL = %d, %v; want 3", n, err)
	}
}

func TestOrderByRaw(t *testing.T) {
	db := setup(t)
	ctx := context.Background()

	// age 30 first (Jane, Ann), then Bob; ties broken case-insensitively by name.
	users, err := playsql.Query[User](db).OrderByRaw("CASE WHEN age = 30 THEN 0 ELSE 1 END").
		OrderByRaw("lower(name) ASC").Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, u := range users.All() {
		names = append(names, u.Name)
	}
	if got := strings.Join(names, ","); got != "Ann,Jane,Bob" {
		t.Fatalf("order = %s, want Ann,Jane,Bob", got)
	}
}
