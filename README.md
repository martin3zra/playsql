# playsql

[![CI](https://github.com/martin3zra/playsql/actions/workflows/ci.yml/badge.svg)](https://github.com/martin3zra/playsql/actions/workflows/ci.yml)

An Eloquent-style ORM for Go — concurrency-safe, no global state, metadata-driven.
Four dialects (SQLite, PostgreSQL, MySQL, SQL Server), eager-loaded relationships
with no N+1, and an optional generic query API.

```go
users, err := playsql.Query[User](db).
    WhereEq("active", true).
    With("Posts").
    OrderBy("created_at", playsql.Desc).
    Get(ctx)
```

## Install

```bash
go get github.com/martin3zra/playsql
```

playsql imports **no** SQL drivers — add the one you use:

```go
import (
    _ "modernc.org/sqlite"               // sqlite   (pure Go, no CGO)
    _ "github.com/lib/pq"                // postgres
    _ "github.com/go-sql-driver/mysql"   // mysql
    _ "github.com/microsoft/go-mssqldb"  // sqlserver
)
```

## Connect

Provide a full DSN via `Source`, or the individual fields:

```go
db, err := playsql.Open(playsql.Config{
    Driver: playsql.Postgres,
    Source: "postgres://user:pass@localhost:5432/app?sslmode=disable",
})
defer db.Close()
```

| Driver | `Config.Driver` | example `Source` |
|---|---|---|
| SQLite | `playsql.SQLite` | `app.db` or `:memory:` |
| PostgreSQL | `playsql.Postgres` | `postgres://user:pass@host:5432/db?sslmode=disable` |
| MySQL | `playsql.MySQL` | `user:pass@tcp(host:3306)/db?parseTime=true` |
| SQL Server | `playsql.SQLServer` / `playsql.MSSQL` | `sqlserver://user:pass@host:1433?database=db` |

Pool settings: `MaxOpenConns`, `MaxIdleConns`, `ConnMaxLifetime`.

### SQLite: PRAGMAs and write locking

SQLite settings such as `foreign_keys` and `journal_mode` are **per connection**, and the pool opens several. Put
them in the DSN (modernc.org/sqlite accepts `_pragma` repeated, and `_txlock`) so every pooled connection gets them:

```go
db, err := playsql.Open(playsql.Config{
    Driver: playsql.SQLite,
    Source: "app.db?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate",
})
```

`busy_timeout` makes a second writer wait instead of failing with `SQLITE_BUSY`, and `_txlock=immediate` takes the
write lock when a transaction begins, so the wait happens up front rather than at the first write inside it.

### Wrapping an existing connection

When another layer already owns the connection — a shared `*sql.DB`, or a
single-connection test transaction (e.g. [go-txdb](https://github.com/DATA-DOG/go-txdb)) —
use `Use` / `UseTx` instead of `Open`. They wrap the handle you pass without
calling `sql.Open`, and select the grammar by **dialect name** rather than by the
real driver, so you can speak the `"postgres"` grammar over a `"txdb"` driver:

```go
sqlDB, _ := sql.Open("txdb", dsn)       // your handle, your lifecycle
db, err := playsql.Use(sqlDB, "postgres")
// ...
tx, _ := sqlDB.BeginTx(ctx, nil)
ptx, err := playsql.UseTx(tx, "postgres")
```

The caller owns the wrapped handle: don't call `db.Close()` on a `Use`d `DB`
(it would close the connection you passed). An unknown dialect returns an
`"unsupported dialect"` error rather than panicking later.

## Models

A model is a plain struct. Columns come from the `db` tag (else `json`, else
snake_case of the field); the table is `TableName()` if defined, otherwise the
snake-cased, pluralized type name.

```go
type User struct {
    playsql.Model                          // optional: exists + dirty tracking
    ID        int64     `db:"id" play:"pk,incrementing"`
    Name      string    `db:"name" play:"fillable"`
    Email     string    `db:"email" play:"fillable"`
    Role      string    `db:"role" play:"guarded"`
    CreatedAt time.Time `db:"created_at"`
    UpdatedAt time.Time `db:"updated_at"`
}
```

`play` tag options: `pk`, `incrementing`, `fillable`, `guarded`, `softdelete`,
`cast=<name>`, `pivot`, and the relation kinds below. `created_at`/`updated_at`
columns are managed automatically.

Embed `playsql.Model` to opt into `exists` tracking (so `Save` knows insert vs
update) and dirty tracking (so `Update` writes only changed columns).

## Query

Two equivalent styles — typed (`Query[T]`) or untyped (`db.Model`):

```go
// typed: returns collection.Collection[User]
users, err := playsql.Query[User](db).WhereEq("active", true).Get(ctx)

// untyped: scans into a destination
var users []User
err := db.Model(&User{}).WhereEq("active", true).Get(ctx, &users)
```

Predicates (all bound, never interpolated):

```go
.Where("age", ">", 18)
.WhereEq("status", "active").OrWhere("status", "=", "trial")
.WhereIn("id", 1, 2, 3)            // or WhereIn("id", []int64{1,2,3})
.WhereNull("deleted_at").WhereNotNull("verified_at")
.OrWhereNull("ends_at").OrWhereNotNull("trial_until")
.WhereBetween("age", 18, 65)
.WhereGroup(func(q *playsql.Builder) { q.WhereEq("a", 1).OrWhere("b", "=", 2) })
.WhereJSON("prefs", "theme", "=", "dark")   // JSON column path
```

Shaping + terminals: `Select`, `OrderBy`, `Limit`/`Offset` (`Take`/`Skip`),
`Get`, `First`, `Find(id)`, `Count`, `Sum`, `Avg`, `Paginate`.

`OrderByRaw` adds a verbatim sort term, direction included, for keys the
column form can't express. Like `WhereRaw` it is **bind-free** and emitted
as-is (never interpolate untrusted input); keep it portable if the query runs
on several dialects:

```go
q.OrderBy("pinned", playsql.Desc).OrderByRaw("LOWER(name) ASC")
q.OrderByRaw("COALESCE(updated_at, created_at) DESC")
```

`Sum` and `Avg` return a `float64` (drivers disagree on the type of a SUM) and
0 when nothing matches; `SumRaw` totals a bind-free expression. Like `Count`
they ignore ordering, paging and locks:

```go
total, err := db.Model(&Order{}).WhereEq("customer_id", id).Sum(ctx, "amount")
weighted, err := db.Model(&Usage{}).SumRaw(ctx, "input_tokens + output_tokens / 10")
```

```go
// offset pagination — typed: TypedPage[User]{ Items, Total, Page, PerPage, LastPage }
res, err := playsql.Query[User](db).OrderBy("id", playsql.Asc).Paginate(ctx, page, 20)

// offset — untyped: fills dest, returns metadata
var users []User
p, err := db.Model(&User{}).Paginate(ctx, &users, page, 20)

// cursor (keyset) pagination — seek-based, fast at any depth
res, err := playsql.Query[User](db).CursorPaginate(ctx, playsql.Cursor{
    Column: "id", After: lastID, Limit: 20, // After nil starts at the beginning
})
// res.Items, res.HasMore, res.NextCursor (pass as the next After)

// composite cursor — a non-unique sort key plus a unique tiebreaker
res, err := playsql.Query[User](db).CursorPaginate(ctx, playsql.Cursor{
    Keys:  []playsql.CursorKey{{Column: "created_at"}, {Column: "id"}},
    After: lastCursor, // []any{lastCreatedAt, lastID}; NextCursor returns the same shape
    Limit: 20,
})
```

Cursor pagination orders by the key(s) and seeks past `After` — no `OFFSET`, so
it stays fast for deep pages. A single `Column` must be unique and monotonic
(e.g. the primary key); paging by a non-unique column alone **skips rows on
ties**. Add a unique tiebreaker via composite `Keys` (e.g. `created_at` + `id`)
to page non-unique columns safely.

### Conditional clauses

`When` applies a closure only if a condition holds, so optional filters stay in
the chain instead of breaking it up with `if` statements. `Unless` is the same
with the condition inverted.

```go
// instead of:
//   if customerType != "all" {
//       q = q.WhereEq("customer_type", customerType)
//   }
q = q.When(customerType != "all", func(q *playsql.Builder) {
    q.WhereEq("customer_type", customerType)
})

q = q.Unless(showAll, func(q *playsql.Builder) {
    q.WhereEq("active", true)
})
```

Both take an optional third closure, run when the condition takes the other
branch:

```go
q = q.When(sortByName,
    func(q *playsql.Builder) { q.OrderBy("name", playsql.Asc) },
    func(q *playsql.Builder) { q.OrderBy("id", playsql.Asc) })
```

Unlike Laravel's `when($value, ...)`, the condition is a plain `bool` — Go has
no truthiness — and the closure receives only the builder. Available on both
`Builder` and `Query[T]`.

### Request-driven filters

`ApplyFilters` turns HTTP query parameters into query constraints from an
allow-list declared per model. Implement `Filterable` by returning a `FilterMap`
that maps each query-param name to a handler. Only params present in the request
are applied; unknown params (and declared filters the request omits) are ignored.

```go
type LessonFilters struct{}

func (LessonFilters) Filters() playsql.FilterMap {
    return playsql.FilterMap{
        "difficulty": func(b *playsql.Builder, v playsql.FilterValue) {
            b.WhereEq("difficulty", v.String())
        },
        "id": func(b *playsql.Builder, v playsql.FilterValue) {
            b.WhereIn("id", v.CSVInts()...) // ?id=1,2,3
        },
        "age": func(b *playsql.Builder, v playsql.FilterValue) {
            op, n := v.OperatorInt() // ?age=>=30  ->  ">=", 30
            b.Where("age", op, n)
        },
        "search": func(b *playsql.Builder, v playsql.FilterValue) {
            b.Where("title", "LIKE", "%"+v.String()+"%")
        },
    }
}

// GET /lessons?difficulty=hard&age=>=30&id=1,2,3
lessons, err := playsql.Query[Lesson](db).
    ApplyFilters(r.URL.Query(), LessonFilters{}).
    Get(ctx)
```

The handler receives a `FilterValue`, not a raw string, because query params are
always strings but binding a string to a numeric column errors on some drivers
(Postgres). Coerce explicitly with its accessors — a coercion failure records an
error that surfaces at the terminal op:

| Accessor | Use | Example input |
| --- | --- | --- |
| `String()` | raw value | `?q=go` |
| `Int()` / `Int64()` / `Float()` | numeric column | `?age=30` |
| `Bool()` | `1/0`, `t/f`, `true/false` | `?active=true` |
| `CSV()` / `CSVStrings()` / `CSVInts()` | `WhereIn(col, v.CSVInts()...)` | `?id=1,2,3` |
| `All()` | repeated key | `?tag=a&tag=b` |
| `Operator()` | request-supplied operator | `?age=>=30` → `">=", "30"` |
| `OperatorInt()` / `OperatorFloat()` | operator + numeric value | `?age=>=30` → `">=", 30` |

`Operator()` recognizes `>=`, `<=`, `<>`, `!=`, `>`, `<`, `=`, defaulting to `=`
when the value carries none. Params are flat (no `filter[...]` wrapper) and the
input is stdlib `url.Values`, so any framework's query accessor feeds it — e.g.
forge's `ctx.QueryValues()`. Available on both `Builder` and `Query[T]`.

### Developer experience

`Tap`, `Scope`, `Debug` and `DD` are ergonomics helpers — they compose and
inspect a query, they do not extend the SQL surface. All are available on both
`Builder` and `Query[T]`.

**`Tap`** runs a side effect inline and returns the same builder, so logging or
an assertion can sit in a chain without breaking it:

```go
playsql.Query[Invoice](db).
    Where("company_id", "=", companyID).
    Tap(func(q *playsql.TypedBuilder[Invoice]) {
        if debug {
            log.Println(q.SQL())
        }
    }).
    Get(ctx)
```

**`Scope`** composes named, reusable constraints. A `QueryScope[T]` is just a
function that shapes the builder — opt-in and applied explicitly (distinct from
the ctx-aware, auto-applied [global scopes](#global-scopes)):

```go
func Company(id int) playsql.QueryScope[Invoice] {
    return func(q *playsql.TypedBuilder[Invoice]) { q.WhereEq("company_id", id) }
}

func Active() playsql.QueryScope[Invoice] {
    return func(q *playsql.TypedBuilder[Invoice]) { q.WhereNull("deleted_at") }
}

playsql.Query[Invoice](db).
    Scope(
        Company(companyID),
        Active(),
    ).
    Get(ctx)
```

**`SQL`** and **`Args`** return the rendered SELECT and its bind arguments
without executing — useful inside `Tap`, tests, or your own logging:

```go
q := playsql.Query[User](db).WhereEq("age", 30)
q.SQL()  // SELECT "id", "name", "age" FROM "users" WHERE "age" = ?
q.Args() // [30]
```

**`Debug`** enables SQL logging for that one builder only (not global state): it
prints the SQL, args and execution duration for each statement it runs.

```go
playsql.Query[Invoice](db).
    Scope(
        Company(companyID),
        Active(),
    ).
    Debug().
    Get(ctx)
```

```
[playsql]

SQL:
SELECT * FROM users WHERE company_id = ?

Args:
[5]

Duration:
1.42ms
```

By default it writes via the standard library `log` package; implement
`playsql.Logger` to route the output elsewhere.

**`DD`** ("dump and die") dumps the pending query — SQL, bindings, model, table,
columns, eager loads and scopes — and stops execution *before the statement is
sent*, by panicking with `playsql.DumpAndDie`:

```go
playsql.Query[Invoice](db).
    Where("id", "=", 15).
    DD().
    First(ctx)
```

Because it panics with a dedicated type rather than calling `os.Exit`, it stays
testable — recover the `DumpAndDie` value and inspect its `Dump` field.

## Query events

`Debug` watches one builder. `Listen` watches the whole connection: it registers
a callback that runs after **every** statement the connection executes — builder
terminals, struct writes, raw queries, eager loads, pivot writes, and anything
inside a transaction.

```go
db.Listen(func(e playsql.QueryEvent) {
    slog.Info("query",
        "sql", e.SQL,        // as sent, placeholders unresolved
        "args", e.Args,      // bind arguments
        "dur", e.Duration,   // measured around the driver call
        "err", e.Err,        // non-nil when the statement failed
        "op", e.Op,          // OpQuery | OpQueryRow | OpExec
        "in_tx", e.InTx,
    )
})
```

The event also carries the `Ctx` the statement ran under, so a listener can pull
a trace or tenant ID out of it.

Listeners **observe**; they cannot alter, abort or retry a statement — shaping
queries is what [scopes](#global-scopes) and [filters](#request-driven-filters)
are for. A listener runs synchronously on the goroutine that issued the query, so
a slow listener slows the query. A panicking listener is contained: the panic is
swallowed and the query still returns.

Register listeners during setup, before the DB serves queries. Registering
concurrently with in-flight queries is a data race, the same way `http.Handle`
after `ListenAndServe` is.

Statements halted by `DD` never reach the database, so they emit no event.
Statements under `Debug` emit one as usual, on top of the debug log line.

### Monitoring cumulative query time

The query that kills a request is often not one slow query but forty fast ones.
`WhenQueryingForLongerThan` fires when the statements of a **single unit of
work** have cumulatively spent longer than a threshold in the database:

```go
db.WhenQueryingForLongerThan(500*time.Millisecond,
    func(e playsql.QueryEvent, s playsql.QueryStats) {
        slog.Warn("slow request",
            "db_total", s.Total,     // cumulative time in this scope
            "queries", s.Count,      // statements in this scope
            "slowest", s.Slowest.SQL,
            "tipped_by", e.SQL)      // the statement that crossed the line
    })
```

A unit of work is marked with `TrackQueryTime`, which seeds an accumulator on the
context. Every statement run under that context adds to it:

```go
func QueryTime(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        ctx := playsql.TrackQueryTime(r.Context())
        next.ServeHTTP(w, r.WithContext(ctx))
    })
}
```

This is the one place playsql deliberately does not copy Laravel. There,
`whenQueryingForLongerThan` counts on a field of the connection, and PHP's
process-per-request model makes that per-request for free. A Go `*DB` is
long-lived and shared by every goroutine in the process, so a counter on the
connection would trip on aggregate traffic rather than on any one slow request —
and would fire once for the life of the process unless something reset it. The
scope is therefore explicit, and the context is what carries it.

The consequences of that choice:

- A handler fires **at most once per scope**. A new request is a new scope, which
  re-arms it — so there is no `allowQueryDurationHandlersToRunAgain` equivalent,
  and nothing to reset. Long-lived workers call `TrackQueryTime` per iteration.
- Statements run under a context that never went through `TrackQueryTime`
  accumulate nothing and fire no handler. Forget the middleware and you get
  silence — so playsql logs a one-time warning the first time this happens while
  a handler is registered.
- Scopes do not nest: `TrackQueryTime` on an already-tracked context starts a
  fresh, independent accumulator.

Read a scope's running totals at any point with `Stats`:

```go
s := playsql.Stats(ctx) // QueryStats{Total, Count, Slowest}
```

Handlers, like listeners, run synchronously, are panic-isolated, and must be
registered during setup.

### Lifetime counters

Independent of any scope, a connection counts everything it has ever run — the
process-wide view, for a metrics endpoint:

```go
db.TotalQueryDuration() // time.Duration spent executing statements
db.QueryCount()         // statements executed
db.ResetQueryStats()    // zero both (for a benchmark or a test)
```

> **`Op == OpQueryRow` reports a near-zero duration.** `database/sql` defers the
> driver work of a single-row query to `Scan`, which happens after playsql's
> timer has stopped, so its `Duration` is ~0 and its `Err` is always nil. This
> affects `Count` and the Postgres insert-returning-id path, whose time is
> therefore undercounted in every total above. `Debug` has always had the same
> blind spot.

## Write

Struct-based (full model lifecycle, fires hooks):

```go
u := &User{Name: "Jane", Email: "jane@x.com"}
db.Insert(ctx, u)        // sets generated id + timestamps
u.Name = "Janet"
db.Save(ctx, u)          // insert or update; updates only changed columns
db.Delete(ctx, u)        // soft-deletes if the model is soft-deletable
```

Map-based (mass assignment from a request/form; respects fillable/guarded):

```go
db.Model(&User{}).Insert(ctx, data)              // -> id
db.Model(&User{}).Create(ctx, &u, data)          // insert + hydrate
db.Model(&User{}).Where(...).Update(ctx, data)   // -> rows affected
db.Model(&User{}).InsertMany(ctx, []data)        // bulk
db.Model(&User{}).Upsert(ctx, rows, conflictCols, updateCols)
```

`InsertMany` and `Upsert` split a large batch into as few statements as the
dialect allows (65535 bind parameters on PostgreSQL/MySQL, 32766 on SQLite,
2100 parameters and 1000 rows on SQL Server). The statements are not atomic on
their own: run the call inside `db.Tx` when the rows must land together.

`IsUniqueViolation` recognizes a unique or primary-key violation from any
supported driver (it inspects the drivers' error types without importing
them), so duplicate checks stay portable:

```go
if err := db.Insert(ctx, &user); playsql.IsUniqueViolation(err) {
    return errEmailTaken
}
```

`UpdateReturning` updates and returns the affected rows, via `RETURNING`
(PostgreSQL, SQLite) or `OUTPUT INSERTED` (SQL Server). MySQL has no equivalent
and returns an error.

```go
var updated []User
db.Model(&User{}).Where("active", "=", false).
    Returning("id", "name").
    UpdateReturning(ctx, map[string]any{"active": true}, &updated)

// Generic form returns a collection.Collection[T] directly:
rows, _ := playsql.Query[User](db).
    WhereEq("active", false).
    Returning("id", "name").
    UpdateReturning(ctx, map[string]any{"active": true})
```

A `WITH` clause (CTE) can prefix an update — compute something once, then update
against it. `WithCTE` takes **verbatim, bind-free** SQL; `WhereRaw` references it
(never interpolate untrusted input):

```go
// Mark every product priced below the average as cheap.
db.Model(&Product{}).
    WithCTE("avg_price", "SELECT AVG(price) AS value FROM products").
    WhereRaw("price < (SELECT value FROM avg_price)").
    Update(ctx, map[string]any{"cheap": true})
```

`WithCTEQuery` builds the CTE from a sub-query builder instead, so it **can**
carry bound parameters — their placeholders are renumbered to lead the
statement:

```go
cheap := db.Model(&Product{}).Select("id").Where("price", "<", threshold)
db.Model(&Product{}).
    WithCTEQuery("cheap", cheap).
    WhereRaw("id IN (SELECT id FROM cheap)").
    Update(ctx, map[string]any{"on_sale": true})
```

## Raw queries

For statements the builder cannot express. `Exec` runs a raw write; `Raw` scans
a query into a slice of models (column→field mapping from metadata); `RawQuery`
is its generic form.

```go
db.Exec(ctx, `UPDATE users SET seen_at = now() WHERE id = $1`, id)

var users []User
db.Raw(ctx, &users, `SELECT * FROM users WHERE age > ?`, 18)

users, err := playsql.RawQuery[User](db, ctx, `SELECT * FROM users WHERE age > ?`, 18)
```

`Raw`/`RawQuery` scan into any `db`-tagged struct — it need not be a registered
model, so aggregates and joins map cleanly:

```go
type Report struct {
    Bucket string `db:"bucket"`
    Total  int64  `db:"total"`
}
var rows []Report
db.Raw(ctx, &rows, `SELECT region AS bucket, SUM(amount) AS total FROM sales GROUP BY region`)
```

A single value comes back via `RawScalar`; for shapes none of these fit, drop to
`RawRows` and scan the `*sql.Rows` yourself (you own them — `Close` when done).

```go
n, _ := playsql.RawScalar[int64](db, ctx, `SELECT COUNT(*) FROM users`)

rows, _ := db.RawRows(ctx, `SELECT name, age FROM users`)
defer rows.Close()
for rows.Next() { /* rows.Scan(&name, &age) */ }
```

## Relationships

Declared with `play` tags; eager-loaded with `With`, each as one batched query
(no N+1):

```go
type Blog struct {
    ID       int64      `db:"id" play:"pk,incrementing"`
    Comments []*Comment `play:"hasMany"`
    Author   *User      `play:"belongsTo"`
    Tags     []*Tag     `play:"belongsToMany,pivot=blog_tag,withPivot=added_at"`
}

db.Model(&Blog{}).With("Comments", "Author").Get(ctx, &blogs)
db.Model(&Blog{}).With("Comments.Author").Get(ctx, &blogs)          // nested
db.Model(&Blog{}).WithConstraint("Comments", func(q *playsql.Builder) {
    q.WhereEq("approved", true)
}).Get(ctx, &blogs)                                                  // constrained
```

Keys match by value whatever Go type each side declares: a nullable `*int64`
or `sql.NullInt64` foreign key loads its `int64` owner, an `int` key matches an
`int64` one, and a `NULL` key loads nothing.

Kinds: `hasOne`, `hasMany`, `belongsTo`, `belongsToMany` (with `withPivot`),
`hasOneThrough`, `hasManyThrough`, `morphOne`, `morphMany`. Keys follow Eloquent
conventions and are overridable (`foreignKey=`, `localKey=`, `through=`, …).

### Polymorphic relations (morphOne / morphMany)

One child table attached to many different parent types via a `(type, id)` pair
— comments/images/notes/tags on posts, videos, users, … Declare the
polymorphic name with `morph=`; the child needs `<name>_id` and `<name>_type`
columns:

```go
type Post struct {
    playsql.Model
    ID     int64     `db:"id" play:"pk,incrementing"`
    Images []*Image  `play:"morphMany,morph=imageable"`
}
type User struct {
    playsql.Model
    Avatar *Image `play:"morphOne,morph=imageable"`
}
type Image struct {
    ID            int64  `db:"id" play:"pk,incrementing"`
    ImageableID   int64  `db:"imageable_id"`
    ImageableType string `db:"imageable_type"`
    URL           string `db:"url"`
}
```

The value stored in `imageable_type` defaults to the parent's table name;
override it by implementing `MorphType() string`. Overrides: `morphId=`,
`morphType=`, `localKey=`. Eager loading (`With`), existence (`Has`/`WhereHas`/
`DoesntHave`), aggregates (`WithCount`/…) and deferred loading (`LoadCount`) all
work like any other relation — the `_type` filter is applied automatically.

The inverse, **`morphTo`** (a child resolving its varied parent), uses an
interface field plus a per-model `MorphOwners` map (no global registry):

```go
type Comment struct {
    playsql.Model
    ID              int64  `db:"id" play:"pk,incrementing"`
    CommentableID   int64  `db:"commentable_id"`
    CommentableType string `db:"commentable_type"`
    Commentable     any    `play:"morphTo,morph=commentable"`
}
func (Comment) MorphOwners() map[string]any {
    return map[string]any{"posts": &Post{}, "videos": &Video{}}
}

db.Model(&Comment{}).With("Commentable").Get(ctx, &comments)
// comment.Commentable is a *Post or *Video (one query per distinct type)
```

`morphTo` supports eager loading; unmapped type values leave the field nil, and
it can't be a nested path segment.

**`morphToMany`** is a many-to-many through a polymorphic pivot (e.g. tags shared
across posts and videos via `taggables(tag_id, taggable_id, taggable_type)`).
Declare the owning side with `morphToMany` and the inverse with `morphedByMany`;
both filter the pivot by the morphable side's type automatically:

```go
type Post struct {
    playsql.Model
    Tags []*Tag `play:"morphToMany,morph=taggable,pivot=taggables"`
}
type Tag struct {
    playsql.Model
    Posts []*Post `play:"morphedByMany,morph=taggable,pivot=taggables"`
}

db.Model(&Post{}).With("Tags").Get(ctx, &posts)  // post.Tags
db.Model(&Tag{}).With("Posts").Get(ctx, &tags)   // tag.Posts (only post-typed rows)
```

### Managing pivots (attach / detach / sync)

Write the join table of a `belongsToMany`/`morphToMany` relation without raw SQL.
The pivot is resolved from the parent model and relation name; morph relations
write/filter the `_type` column automatically.

```go
db.Attach(ctx, &user, "Roles", 1, 2, 3)                 // insert pivot rows
db.AttachWith(ctx, &user, "Roles", 1,                   // + pivot column values
    map[string]any{"assigned_by": "admin"})
db.Detach(ctx, &user, "Roles", 1)                       // remove some
db.Detach(ctx, &user, "Roles")                          // remove all

db.Sync(ctx, &user, "Roles", []any{2, 3})               // make the set exactly {2,3}
db.SyncWithoutDetaching(ctx, &user, "Roles", []any{4})  // add missing, keep rest
db.Toggle(ctx, &user, "Roles", []any{2, 3})             // flip membership
db.UpdatePivot(ctx, &user, "Roles", 1,                  // update pivot columns
    map[string]any{"assigned_by": "system"})
```

`Sync` returns which ids it attached/detached. `Sync`/`Toggle` issue several
statements — wrap the call in `db.Tx` if you need atomicity.

### Filtering by relationship existence

Limit parents by whether a related row exists — compiled as a correlated
`EXISTS` subquery, no JOIN. `Has`/`DoesntHave` check presence/absence; `WhereHas`
adds constraints to the related query; `HasCount` compares the related count.
Relations are named by field and may be dotted for nesting.

```go
// posts that have at least one comment
playsql.Query[Post](db).Has("Comments").Get(ctx)

// posts with three or more comments
playsql.Query[Post](db).HasCount("Comments", ">=", 3).Get(ctx)

// posts with no comments
playsql.Query[Post](db).DoesntHave("Comments").Get(ctx)

// posts having a comment whose content matches
playsql.Query[Post](db).WhereHas("Comments", func(q *playsql.Builder) {
    q.Where("content", "like", "code%")
}).Get(ctx)

// shorthand for a single related condition
playsql.Query[Post](db).WhereRelation("Comments", "approved", "=", false).Get(ctx)

// nested: posts having a comment that has an image
playsql.Query[Post](db).Has("Comments.Images").Get(ctx)
```

Works the same across every relation kind:

```go
// belongsTo — comments that belong to an existing post
playsql.Query[Comment](db).Has("Post").Get(ctx)

// belongsToMany — users that have any role (through the pivot)
playsql.Query[User](db).Has("Roles").Get(ctx)
// ...users with three or more roles (counts pivot rows)
playsql.Query[User](db).HasCount("Roles", ">=", 3).Get(ctx)
// ...users having the "admin" role
playsql.Query[User](db).WhereRelation("Roles", "name", "=", "admin").Get(ctx)

// hasManyThrough — countries that have posts (through users)
playsql.Query[Country](db).Has("Posts").Get(ctx)
// ...countries with ten or more posts (counts far rows exactly)
playsql.Query[Country](db).HasCount("Posts", ">=", 10).Get(ctx)
// ...countries with no posts
playsql.Query[Country](db).DoesntHave("Posts").Get(ctx)
```

Also: `OrHas`, `OrDoesntHave`, `OrWhereHas`, `OrWhereDoesntHave`,
`WhereHasCount`, `OrWhereRelation`. Soft-deleted related rows are excluded by
default. All relation kinds are supported — `hasMany`, `hasOne`, `belongsTo`,
`belongsToMany`, `hasManyThrough`, `hasOneThrough` — compiled as nested `EXISTS`
through the pivot/intermediate table (no JOIN). The count form is not allowed on
nested (dotted) paths. `belongsToMany` counts pivot rows (equal to the related
count for a duplicate-free pivot); `has*Through` counts the far rows exactly via
an `IN` subquery.

### Aggregating related models

Pull a per-parent aggregate over a relation as an extra column, without loading
the related rows — `WithCount`, `WithSum`, `WithAvg`, `WithMin`, `WithMax`,
`WithExists` (each a correlated subquery, no JOIN). The default column name is
`{relation}_{func}[_{column}]` (`comments_count`, `comments_sum_votes`,
`comments_exists`); override with `As`, constrain with `Constrain`, and
aggregate only distinct values with `Distinct` — `WithCount("Orders",
playsql.Distinct("customer_id"), playsql.As("customers"))` counts distinct
customers rather than orders.

```go
playsql.Query[Post](db).
    WithCount("comments").
    WithSum("comments", "votes").
    WithExists("comments").
    WithCount("comments", playsql.As("pending_count"),
        playsql.Constrain(func(q *playsql.Builder) { q.WhereEq("approved", false) })).
    Get(ctx)
```

The result has two possible homes, and they coexist:

- **Typed field** — declare a `db`-tagged field matching the column name and tag
  it `play:"readonly"` (scanned, never written, excluded from default selects):

  ```go
  type Post struct {
      playsql.Model
      ID            int64 `db:"id" play:"pk,incrementing"`
      CommentsCount int64 `db:"comments_count" play:"readonly"`
  }
  // post.CommentsCount
  ```

- **Dynamic bag** — if the model embeds `playsql.Model` and has no matching
  field, the value lands in an aggregate bag:

  ```go
  n, ok := post.Aggregate("comments_count") // raw value
  post.CountOf("comments")                  // -> comments_count as int64
  post.SumOf("comments", "votes")           // -> comments_sum_votes as int64
  ```

Works across all relation kinds (many-to-many and through aggregate over the
related/far table via an `IN` subquery).

**Deferred loading.** Compute an aggregate for models you have *already*
retrieved, in one batched `GROUP BY` query — `LoadCount`, `LoadSum`, `LoadAvg`,
`LoadMin`, `LoadMax`, `LoadExists`. They accept a single model or a slice and
fill the same destinations (typed field or aggregate bag):

```go
var post Post
db.Model(&Post{}).Find(ctx, &post, id)
db.LoadCount(ctx, &post, "comments")                 // post.CommentsCount / post.CountOf("comments")

var posts []Post
db.Model(&Post{}).Get(ctx, &posts)
db.LoadSum(ctx, &posts, "comments", "votes")
db.LoadCount(ctx, &posts, "comments", playsql.As("approved_count"),
    playsql.Constrain(func(q *playsql.Builder) { q.WhereEq("approved", true) }))
```

Deferred loading covers `hasMany`, `hasOne`, and `belongsTo`; for
`belongsToMany`/`has*Through` use the query-time `With*` methods.

### Subquery selects and ordering

Pull a scalar from another table as a column (`AddSelect`) or sort by one
(`OrderBySubquery`), in a single query. The subquery is an ordinary builder for
the other table, correlated with `WhereColumn` (compare two columns; a dotted
name references the outer table):

```go
sub := db.Model(&Flight{}).Select("name").
    WhereColumn("destination_id", "=", "destinations.id").
    OrderBy("arrived_at", playsql.Desc).Limit(1)

// add the most-recent flight name as a column
playsql.Query[Destination](db).AddSelect("last_flight", sub).Get(ctx)

// sort destinations by their latest flight arrival
playsql.Query[Destination](db).
    OrderBySubquery(
        db.Model(&Flight{}).Select("arrived_at").
            WhereColumn("destination_id", "=", "destinations.id").
            OrderBy("arrived_at", playsql.Desc).Limit(1),
        playsql.Desc).
    Get(ctx)
```

The `AddSelect` value scans into a matching `db`-tagged field (tag it
`play:"readonly"`) or the `playsql.Model` aggregate bag, same as the `With*`
columns.

## Soft deletes

Add a `deleted_at` field tagged `play:"softdelete"`. Queries then exclude
trashed rows automatically; `Delete` stamps `deleted_at`.

```go
.WithTrashed()    // include trashed
.OnlyTrashed()    // only trashed
db.Restore(ctx, &u)
db.ForceDelete(ctx, &u)
```

## Global scopes

A model can declare scopes that are applied to every query automatically — for
multi-tenancy, active-only filters, etc. A scope reads request-scoped values
from `ctx` and may reject the query (so a missing tenant fails instead of leaking
rows).

```go
func (Post) Scopes() []playsql.Scope { return []playsql.Scope{TenantScope{}} }

type TenantScope struct{}
func (TenantScope) Apply(ctx context.Context, b *playsql.Builder) error {
    tid, ok := ctx.Value(tenantKey{}).(int64)
    if !ok { return errors.New("no tenant in context") }
    b.WhereEq("tenant_id", tid)
    return nil
}

db.Model(&Post{}).Get(ctx, &posts)              // scoped to the ctx tenant
db.Model(&Post{}).WithoutGlobalScopes().Get(...) // bypass
```

Scopes apply to reads, mass updates, and deletes; user predicates are grouped so
a scope can't be escaped by an `OR`.

## Casts

`play:"cast=json"` (de)serializes struct/slice/map columns. A nil pointer,
slice or map is written as SQL `NULL`, `NULL` reads back as the zero value, and
a stored value that doesn't decode fails the query. Register custom casts:

```go
playsql.RegisterCaster("csv", csvCaster{}) // implements Decode/Encode
// type Settings struct{ Tags []string `db:"tags" play:"cast=csv"` }
```

## Hooks

Implement any subset; a `Before*` error aborts the operation.

```go
func (u *User) BeforeCreate(ctx context.Context) error { /* validate */ return nil }
func (u *User) AfterDelete(ctx context.Context) error  { /* cleanup  */ return nil }
```

## Transactions

```go
err := db.Tx(ctx, func(tx *playsql.Tx) error {
    if err := tx.Save(ctx, &a); err != nil {
        return err // rolls back
    }
    return tx.Save(ctx, &b)
})
```

The closure receives a `*Tx`, so transaction code cannot accidentally run on a
non-transactional connection.

### Pessimistic locking

`LockForUpdate` blocks other writers and shared locks until the transaction
ends; `SharedLock` blocks writers but lets other readers take a shared lock.

```go
err := db.Tx(ctx, func(tx *playsql.Tx) error {
    var account Account
    if err := tx.Model(&Account{}).WhereEq("id", id).
        LockForUpdate().First(ctx, &account); err != nil {
        return err
    }
    account.Balance -= 100
    return tx.Save(ctx, &account)
})
```

Both **require a transaction**. Under autocommit the lock is released before the
rows are scanned, so the query would appear to succeed while protecting nothing;
calling them outside a transaction fails with `ErrLockOutsideTx` at the terminal
op rather than locking nothing silently.

```go
err := db.Model(&Account{}).LockForUpdate().Get(ctx, &accounts)
errors.Is(err, playsql.ErrLockOutsideTx) // true
```

The emitted SQL is dialect-specific:

| Dialect | `LockForUpdate()` | `SharedLock()` |
| --- | --- | --- |
| Postgres | `FOR UPDATE` | `FOR SHARE` |
| MySQL | `FOR UPDATE` | `LOCK IN SHARE MODE` |
| SQL Server | `WITH (ROWLOCK, UPDLOCK, HOLDLOCK)` | `WITH (ROWLOCK, HOLDLOCK)` |
| SQLite | *(no row locks — clause dropped)* | *(dropped)* |

`SkipLocked` skips rows another transaction holds instead of waiting for them,
so concurrent workers each claim a different row of a queue (alone it implies
`LockForUpdate`):

```go
err := db.Tx(ctx, func(tx *playsql.Tx) error {
    var job Job
    err := tx.Model(&Job{}).WhereEq("status", "queued").OrderBy("id", playsql.Asc).
        SkipLocked().First(ctx, &job)
    if err != nil {
        return err // playsql.ErrNotFound: nothing left to claim
    }
    _, err = tx.Model(&Job{}).WhereEq("id", job.ID).Update(ctx, map[string]any{"status": "running"})
    return err
})
```

It is `SKIP LOCKED` on PostgreSQL and MySQL 8+ (whose shared form becomes `FOR
SHARE SKIP LOCKED`), and `READPAST` on SQL Server, which replaces `HOLDLOCK`
there (the two can't be combined; `UPDLOCK` still holds the row to the end of
the transaction). SQLite ignores it.

SQLite has no row-level locking, so the clause is omitted; a transaction there
still serializes writers. `Count` strips the lock (Postgres rejects `FOR UPDATE`
alongside an aggregate), and a lock set inside a subquery closure never reaches
the generated SQL.

## Testing

- `make test` — unit + in-memory SQLite, no external databases.
- `make test-int` — live integration against Postgres/MySQL/SQL Server
  (`make db-up` first, or point `PLAYSQL_*_DSN` at running instances).
- Per-test isolation: register [go-txdb](https://github.com/DATA-DOG/go-txdb)
  over your real DSN, `sql.Open` the txdb driver, and hand the handle to
  `playsql.Use(db, "<dialect>")` (see [Wrapping an existing connection](#wrapping-an-existing-connection)).
  Each test runs in a transaction that rolls back, seeing its own uncommitted data.

## Design principles (enforced invariants)

1. No global mutable state — everything lives on a `session` (`DB` / `Tx`).
2. Metadata is immutable after parse and the single source of truth.
3. Reflection happens once per type, only inside `metadata/`.
4. Fixed pipeline: `ModelMeta → Builder → Grammar → Execution → Scanner → Hydration`.
5. Builder is the only query entry point.

See [DESIGN.md](DESIGN.md) for the full architecture.

## License

MIT — see [LICENSE](LICENSE).
