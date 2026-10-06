// Package grammar owns SQL dialect concerns: identifier quoting, placeholder
// style, and statement assembly. The builder hands it a neutral CompiledQuery;
// the grammar turns it into a driver-specific SQL string + args.
package grammar

import (
	"fmt"
	"strings"
)

// WhereKind classifies a predicate so the grammar can emit the right SQL and
// the right number of placeholders.
type WhereKind int

const (
	WhereBasic      WhereKind = iota // Column Op ?
	WhereIn                          // Column IN (?, ?, ...)
	WhereNotIn                       // Column NOT IN (?, ?, ...)
	WhereNull                        // Column IS NULL
	WhereNotNull                     // Column IS NOT NULL
	WhereBetween                     // Column BETWEEN ? AND ?
	WhereNotBetween                  // Column NOT BETWEEN ? AND ?
	WhereNested                      // ( <Group> )
	WhereJSON                        // <json-extract(Column, Path)> Op ?
	WhereRaw                         // <Raw> verbatim, no binds
	WhereColumn                      // Column Op Second (both wrapped), no bind
	WhereExists                      // [NOT] EXISTS (...) or (SELECT COUNT(*) ...) Op ?
	WhereInSub                       // Column IN (SELECT Sub.Column FROM Sub.Table WHERE ...)
)

// WhereClause is one compiled predicate. All values are bound, never
// interpolated. Boolean is the connector to the previous clause ("AND"/"OR").
type WhereClause struct {
	Kind    WhereKind
	Boolean string // "AND" (default) | "OR"
	Column  string
	Op      string
	Path    string          // WhereJSON: dotted path into the JSON column
	Raw     string          // WhereRaw: verbatim SQL fragment
	Second  string          // WhereColumn: the right-hand column (wrapped, not bound)
	Value   any             // WhereBasic / WhereJSON
	Values  []any           // WhereIn / WhereNotIn / WhereBetween
	Group   []WhereClause   // WhereNested
	Exists  *RelationExists // WhereExists
	Sub     *Subselect      // WhereInSub
}

// Subselect is a single-column correlated subquery used by WhereInSub:
// "SELECT Column FROM Table WHERE Wheres". It backs the exact far-row count for
// has*Through existence. Wheres carries the correlation (and is bind-free in that
// use), threaded through the outer placeholder counter.
type Subselect struct {
	Column string // projected (and compared-against) column, qualified
	Table  string
	Wheres []WhereClause
}

// RelationExists describes a correlated subquery predicate (the EXISTS form
// behind Has/WhereHas/DoesntHave). On holds the correlation (and any join)
// predicates — WhereColumn comparisons that carry no binds; Wheres holds the
// closure constraints and may itself contain nested RelationExists. With CountOp
// empty it renders "[NOT] EXISTS (SELECT 1 FROM Table WHERE ...)"; with CountOp
// set it renders "(SELECT COUNT(*) FROM Table WHERE ...) CountOp ?".
type RelationExists struct {
	Not      bool          // NOT EXISTS (doesntHave); ignored when CountOp is set
	Table    string        // the inner (related) table
	On       []WhereClause // correlation predicates (no binds)
	Wheres   []WhereClause // closure constraints + nested existence
	CountOp  string        // "" => plain EXISTS; else ">=", "<", ... => COUNT(*) form
	CountVal any           // bound value for the COUNT comparison
}

// CompiledQuery is the dialect-neutral description of a SELECT the builder
// produced. It carries no SQL text and no placeholders — those are the
// grammar's job.
type CompiledQuery struct {
	Table      string
	Columns    []string          // empty => SELECT *
	Aggregate  string            // e.g. "COUNT(*)"; overrides Columns, emitted verbatim
	Aggregates []AggregateSelect // extra correlated-subquery columns (withCount/withSum/…)
	SubSelects []SubSelectColumn // arbitrary correlated subquery columns (AddSelect)
	Wheres     []WhereClause
	Orders     []OrderClause
	Limit      int      // 0 => no LIMIT
	Offset     int      // 0 => no OFFSET
	Lock       LockMode // LockNone => no pessimistic lock
	SkipLocked bool     // with Lock: skip rows another transaction holds locked
}

// LockMode selects the pessimistic row lock applied to a SELECT. SQLite has no
// row-level locks and drops the clause; SQL Server expresses it as a table hint
// on the FROM clause rather than a trailing keyword.
type LockMode int

const (
	LockNone   LockMode = iota
	LockUpdate          // FOR UPDATE: blocks other writers and shared locks
	LockShared          // FOR SHARE: blocks writers, allows concurrent readers
)

// SubSelectColumn is an arbitrary correlated subquery emitted as "(<Query>) AS
// Alias" in the select list (the addSelect feature).
type SubSelectColumn struct {
	Query CompiledQuery
	Alias string
}

// AggregateSelect is a correlated scalar subquery emitted as an extra select
// column, e.g. "(SELECT COUNT(*) FROM comments WHERE comments.post_id =
// posts.id) AS comments_count". On carries the correlation (WhereColumn, or
// WhereInSub for many-to-many/through); Wheres carries constraint/soft-delete
// predicates. Func EXISTS renders a CASE WHEN EXISTS form (SQL Server forbids a
// bare EXISTS in a select list).
type AggregateSelect struct {
	Func   string // COUNT | SUM | AVG | MIN | MAX | EXISTS
	Column string // aggregated column (qualified); "" => COUNT(*); ignored for EXISTS
	// Distinct aggregates only distinct values of Column: COUNT(DISTINCT col).
	Distinct bool
	Table    string
	On       []WhereClause
	Wheres   []WhereClause
	Alias    string
}

// OrderClause is one ORDER BY term. Direction is "ASC" or "DESC". When Sub is
// set the term is a correlated subquery — "ORDER BY (<Sub>) <Direction>". When
// Raw is set the term is emitted verbatim (direction included) and the other
// fields are ignored.
type OrderClause struct {
	Column    string
	Direction string
	Sub       *CompiledQuery
	Raw       string
}

// DeleteStmt describes a DELETE.
type DeleteStmt struct {
	Table  string
	Wheres []WhereClause
}

// InsertStmt describes an INSERT. Values are supplied by the caller in Columns
// order, repeated Rows times for bulk inserts. The grammar only needs the
// column names, row count, and key info.
type InsertStmt struct {
	Table        string
	Columns      []string
	Rows         int // number of value tuples; 0 or 1 => single row
	PrimaryKey   string
	Incrementing bool
}

// CTE is a common table expression prepended to a statement as
// WITH <Name> AS (...). Provide either Query (a structured subquery whose binds
// are renumbered to lead the statement) or SQL (verbatim text, which must carry
// no bind parameters). Query takes precedence when both are set.
type CTE struct {
	Name  string
	SQL   string         // verbatim, bind-free
	Query *CompiledQuery // structured; binds threaded before the outer statement
}

// UpdateStmt describes an UPDATE. Set columns first, then Wheres; the grammar
// numbers placeholders contiguously across both. Optional CTEs prepend a WITH
// clause; optional Returning names columns to return from the affected rows
// (RETURNING on Postgres/SQLite, OUTPUT INSERTED on SQL Server; MySQL has none).
type UpdateStmt struct {
	Table     string
	Columns   []string // SET columns
	Wheres    []WhereClause
	CTEs      []CTE    // optional WITH ... prefix
	Returning []string // optional columns to return; empty => none
}

// UpsertStmt describes an INSERT ... ON CONFLICT DO UPDATE. UpdateColumns empty
// means DO NOTHING on conflict.
type UpsertStmt struct {
	Table           string
	Columns         []string
	Rows            int
	ConflictColumns []string
	UpdateColumns   []string
}

// Grammar generates SQL for a specific driver.
type Grammar interface {
	CompileSelect(q CompiledQuery) (sql string, args []any)
	// CompileInsert returns the statement and whether it yields the new id via a
	// RETURNING clause (true) versus the driver's LastInsertId (false).
	CompileInsert(s InsertStmt) (sql string, returnsID bool)
	// CompileUpdate returns the statement and whether it yields the affected
	// rows via a RETURNING/OUTPUT clause (true) — driving Exec vs Query.
	CompileUpdate(s UpdateStmt) (sql string, returnsRows bool)
	CompileDelete(s DeleteStmt) (sql string)
	CompileUpsert(s UpsertStmt) (sql string)
	Wrap(identifier string) string
	Placeholder(n int) string // n is 1-based bind position
	// JSONExtract renders a SQL expression extracting a value (as text) from a
	// JSON column at a dotted path, e.g. "prefs" + "theme" -> the dialect form.
	JSONExtract(column, path string) string
}

// MaxBindParams is the most bind parameters one statement may carry on g's
// dialect: 65535 on PostgreSQL and MySQL (16-bit counters), 32766 on SQLite
// (SQLITE_MAX_VARIABLE_NUMBER since 3.32) and 2100 on SQL Server — less one,
// as the server counts its own.
func MaxBindParams(g Grammar) int {
	switch g.(type) {
	case MSSQL:
		return 2099
	case SQLite:
		return 32766
	default:
		return 65535
	}
}

// MaxInsertRows is the most rows one INSERT … VALUES may list on g's dialect,
// or 0 for no limit beyond MaxBindParams. SQL Server caps a VALUES list at 1000.
func MaxInsertRows(g Grammar) int {
	if _, ok := g.(MSSQL); ok {
		return 1000
	}
	return 0
}

// For returns the grammar for a driver name, or nil if unsupported.
func For(driver string) Grammar {
	switch driver {
	case "sqlite", "sqlite3":
		return SQLite{}
	case "postgres", "pgx":
		return Postgres{}
	case "mysql":
		return MySQL{}
	case "sqlserver", "mssql":
		return MSSQL{}
	default:
		return nil
	}
}

// selectBody writes SELECT … FROM … WHERE … ORDER BY (no row limit) into sb,
// threading the external bind counter n so nested subqueries (aggregate columns,
// AddSelect subqueries, and ORDER BY subqueries) number their placeholders
// contiguously with the parent. hasOrder reports whether an ORDER BY was emitted.
func selectBody(g Grammar, sb *strings.Builder, q CompiledQuery, n *int) (args []any, hasOrder bool) {
	sb.WriteString("SELECT ")

	if q.Aggregate != "" {
		sb.WriteString(q.Aggregate) // verbatim, e.g. COUNT(*)
	} else {
		first := true
		comma := func() {
			if !first {
				sb.WriteString(", ")
			}
			first = false
		}
		if len(q.Columns) > 0 {
			for _, c := range q.Columns {
				comma()
				sb.WriteString(g.Wrap(c))
			}
		} else {
			comma()
			sb.WriteByte('*')
		}
		for _, a := range q.Aggregates {
			comma()
			args = append(args, compileAggregate(g, sb, a, n)...)
		}
		for _, ss := range q.SubSelects {
			comma()
			sb.WriteByte('(')
			args = append(args, writeNestedSelect(g, sb, ss.Query, n)...)
			sb.WriteString(") AS ")
			sb.WriteString(g.Wrap(ss.Alias))
		}
	}

	sb.WriteString(" FROM ")
	sb.WriteString(g.Wrap(q.Table))
	sb.WriteString(lockHint(g, q.Lock, q.SkipLocked))

	if len(q.Wheres) > 0 {
		clause, wargs := compileWheres(g, q.Wheres, n)
		sb.WriteString(" WHERE ")
		sb.WriteString(clause)
		args = append(args, wargs...)
	}

	if len(q.Orders) > 0 {
		sb.WriteString(" ORDER BY ")
		for i, o := range q.Orders {
			if i > 0 {
				sb.WriteString(", ")
			}
			if o.Raw != "" {
				sb.WriteString(o.Raw)
				continue
			}
			if o.Sub != nil {
				sb.WriteByte('(')
				args = append(args, writeNestedSelect(g, sb, *o.Sub, n)...)
				sb.WriteByte(')')
			} else {
				sb.WriteString(g.Wrap(o.Column))
			}
			sb.WriteByte(' ')
			sb.WriteString(o.Direction)
		}
		hasOrder = true
	}

	return args, hasOrder
}

// writeNestedSelect writes a complete inner SELECT (body + dialect row limit)
// into sb, sharing the parent's bind counter. A lock is only meaningful on the
// outermost query, so it is dropped here rather than trusting callers never to
// set one on a subquery.
func writeNestedSelect(g Grammar, sb *strings.Builder, q CompiledQuery, n *int) []any {
	q.Lock = LockNone
	args, hasOrder := selectBody(g, sb, q, n)
	writeLimit(g, sb, q, hasOrder)
	return args
}

// writeLimit appends the dialect row-limiting clause (literal, no binds). SQL
// Server uses OFFSET/FETCH (requiring an ORDER BY — a stable fallback is added);
// the others use LIMIT/OFFSET.
func writeLimit(g Grammar, sb *strings.Builder, q CompiledQuery, hasOrder bool) {
	if _, ok := g.(MSSQL); ok {
		if q.Limit <= 0 && q.Offset <= 0 {
			return
		}
		if !hasOrder {
			sb.WriteString(" ORDER BY (SELECT NULL)")
		}
		fmt.Fprintf(sb, " OFFSET %d ROWS", q.Offset)
		if q.Limit > 0 {
			fmt.Fprintf(sb, " FETCH NEXT %d ROWS ONLY", q.Limit)
		}
		return
	}
	if q.Limit > 0 {
		fmt.Fprintf(sb, " LIMIT %d", q.Limit)
	}
	if q.Offset > 0 {
		fmt.Fprintf(sb, " OFFSET %d", q.Offset)
	}
}

// lockHint returns the SQL Server table hint for a lock mode, including the
// leading space ("" for every other dialect, or for LockNone). SQL Server has no
// FOR UPDATE; the lock rides on the FROM clause instead. HOLDLOCK holds it to
// the end of the transaction, matching the other dialects' semantics. Skipping
// locked rows is READPAST, which SQL Server refuses alongside HOLDLOCK
// (serializable); UPDLOCK alone still holds the update lock to the end of the
// transaction.
func lockHint(g Grammar, m LockMode, skipLocked bool) string {
	if _, ok := g.(MSSQL); !ok {
		return ""
	}
	switch {
	case m == LockUpdate && skipLocked:
		return " WITH (ROWLOCK, UPDLOCK, READPAST)"
	case m == LockShared && skipLocked:
		return " WITH (ROWLOCK, READPAST)"
	case m == LockUpdate:
		return " WITH (ROWLOCK, UPDLOCK, HOLDLOCK)"
	case m == LockShared:
		return " WITH (ROWLOCK, HOLDLOCK)"
	}
	return ""
}

// writeLock appends the trailing lock clause, which must follow LIMIT/OFFSET.
// Only MySQL and Postgres use this position: SQLite has no row locks, and SQL
// Server has already emitted its hint via lockHint. Callers must not invoke this
// for a nested SELECT — a lock is only meaningful on the outermost query.
func writeLock(g Grammar, sb *strings.Builder, m LockMode, skipLocked bool) {
	if m == LockNone {
		return
	}
	switch g.(type) {
	case Postgres:
		if m == LockUpdate {
			sb.WriteString(" FOR UPDATE")
		} else {
			sb.WriteString(" FOR SHARE")
		}
	case MySQL:
		switch {
		case m == LockUpdate:
			sb.WriteString(" FOR UPDATE")
		case skipLocked:
			sb.WriteString(" FOR SHARE") // LOCK IN SHARE MODE takes no SKIP LOCKED
		default:
			sb.WriteString(" LOCK IN SHARE MODE")
		}
	default:
		return
	}
	if skipLocked {
		sb.WriteString(" SKIP LOCKED")
	}
}

// compileSelect assembles a full SELECT with the dialect row limit, threading a
// fresh bind counter through the (possibly nested) query.
func compileSelect(g Grammar, q CompiledQuery) (string, []any) {
	var sb strings.Builder
	n := 0
	args, hasOrder := selectBody(g, &sb, q, &n)
	writeLimit(g, &sb, q, hasOrder)
	writeLock(g, &sb, q.Lock, q.SkipLocked)
	return sb.String(), args
}

// compileSelectOffsetFetch is retained for the SQL Server entry point; writeLimit
// already emits the OFFSET/FETCH form for that dialect.
func compileSelectOffsetFetch(g Grammar, q CompiledQuery) (string, []any) {
	return compileSelect(g, q)
}

// jsonPath turns a dotted path ("a.b") into a SQL/JSON path ("$.a.b"). An empty
// path is the document root "$".
func jsonPath(path string) string {
	if path == "" {
		return "$"
	}
	return "$." + path
}

// compileDelete builds a DELETE with parameterized WHERE predicates.
func compileDelete(g Grammar, s DeleteStmt) string {
	var sb strings.Builder
	sb.WriteString("DELETE FROM ")
	sb.WriteString(g.Wrap(s.Table))
	if len(s.Wheres) > 0 {
		n := 0
		clause, _ := compileWheres(g, s.Wheres, &n)
		sb.WriteString(" WHERE ")
		sb.WriteString(clause)
	}
	return sb.String()
}

// insertInto builds "INSERT INTO <table> (<cols>) VALUES (...)[, (...)]" with
// placeholders numbered across all rows.
func insertInto(g Grammar, table string, cols []string, rows int) string {
	var sb strings.Builder
	sb.WriteString("INSERT INTO ")
	sb.WriteString(g.Wrap(table))
	sb.WriteString(" (")
	for i, c := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(g.Wrap(c))
	}
	sb.WriteString(") VALUES ")

	if rows < 1 {
		rows = 1
	}
	n := 0
	for r := 0; r < rows; r++ {
		if r > 0 {
			sb.WriteString(", ")
		}
		sb.WriteByte('(')
		for c := range cols {
			if c > 0 {
				sb.WriteString(", ")
			}
			n++
			sb.WriteString(g.Placeholder(n))
		}
		sb.WriteByte(')')
	}
	return sb.String()
}

// compileInsert builds an INSERT. returning appends RETURNING (Postgres) to
// yield the generated id; only for a single-row incrementing-key insert.
func compileInsert(g Grammar, s InsertStmt, returning bool) (string, bool) {
	sql := insertInto(g, s.Table, s.Columns, s.Rows)
	if returning && s.Rows <= 1 && s.Incrementing && s.PrimaryKey != "" {
		return sql + " RETURNING " + g.Wrap(s.PrimaryKey), true
	}
	return sql, false
}

// compileUpsert builds INSERT ... ON CONFLICT (cols) DO UPDATE SET c = EXCLUDED.c
// (the Postgres/SQLite form). Empty UpdateColumns yields DO NOTHING.
func compileUpsert(g Grammar, s UpsertStmt) string {
	var sb strings.Builder
	sb.WriteString(insertInto(g, s.Table, s.Columns, s.Rows))

	sb.WriteString(" ON CONFLICT (")
	for i, c := range s.ConflictColumns {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(g.Wrap(c))
	}
	sb.WriteByte(')')

	if len(s.UpdateColumns) == 0 {
		sb.WriteString(" DO NOTHING")
		return sb.String()
	}

	sb.WriteString(" DO UPDATE SET ")
	for i, c := range s.UpdateColumns {
		if i > 0 {
			sb.WriteString(", ")
		}
		w := g.Wrap(c)
		sb.WriteString(w)
		sb.WriteString(" = EXCLUDED.")
		sb.WriteString(w)
	}
	return sb.String()
}

// compileUpsertMySQL builds INSERT ... ON DUPLICATE KEY UPDATE c = VALUES(c).
// MySQL keys off the table's unique indexes, so ConflictColumns is ignored.
// With no UpdateColumns it self-assigns the first column (an idempotent no-op,
// MySQL has no DO NOTHING).
func compileUpsertMySQL(g Grammar, s UpsertStmt) string {
	var sb strings.Builder
	sb.WriteString(insertInto(g, s.Table, s.Columns, s.Rows))
	sb.WriteString(" ON DUPLICATE KEY UPDATE ")

	cols := s.UpdateColumns
	if len(cols) == 0 && len(s.Columns) > 0 {
		cols = s.Columns[:1] // no-op self-assign
	}
	for i, c := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		w := g.Wrap(c)
		sb.WriteString(w)
		sb.WriteString(" = VALUES(")
		sb.WriteString(w)
		sb.WriteByte(')')
	}
	return sb.String()
}

// compileUpdate builds an UPDATE, numbering placeholders contiguously across the
// SET assignments and the WHERE predicates. An optional WITH prefix is emitted
// from s.CTEs. When kw is non-empty (the dialect's return keyword, "RETURNING")
// and columns are requested, a trailing return clause is appended and the second
// result is true. SQL Server differs (OUTPUT mid-statement) and does not use
// this helper for returns.
func compileUpdate(g Grammar, s UpdateStmt, kw string) (string, bool) {
	var sb strings.Builder

	// Structured CTE binds lead the statement; thread n through them before SET.
	n := 0
	writeCTEs(g, &sb, s.CTEs, &n)

	sb.WriteString("UPDATE ")
	sb.WriteString(g.Wrap(s.Table))
	sb.WriteString(" SET ")

	for i, c := range s.Columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		n++
		sb.WriteString(g.Wrap(c))
		sb.WriteString(" = ")
		sb.WriteString(g.Placeholder(n))
	}

	if len(s.Wheres) > 0 {
		clause, _ := compileWheres(g, s.Wheres, &n)
		sb.WriteString(" WHERE ")
		sb.WriteString(clause)
	}

	if kw != "" && len(s.Returning) > 0 {
		sb.WriteString(" ")
		sb.WriteString(kw)
		sb.WriteString(" ")
		sb.WriteString(wrapList(g, s.Returning))
		return sb.String(), true
	}
	return sb.String(), false
}

// writeCTEs emits a "WITH name AS (sql), ..." prefix (with a trailing space)
// when ctes is non-empty. The SQL bodies are verbatim; see CTE.
// writeCTEs emits the "WITH a AS (...), b AS (...) " prefix, threading n through
// any structured CTE subqueries so their placeholders lead the statement. It
// returns the bound args from those subqueries in emission order.
func writeCTEs(g Grammar, sb *strings.Builder, ctes []CTE, n *int) []any {
	if len(ctes) == 0 {
		return nil
	}
	var args []any
	sb.WriteString("WITH ")
	for i, c := range ctes {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(g.Wrap(c.Name))
		sb.WriteString(" AS (")
		if c.Query != nil {
			args = append(args, writeNestedSelect(g, sb, *c.Query, n)...)
		} else {
			sb.WriteString(c.SQL)
		}
		sb.WriteByte(')')
	}
	sb.WriteByte(' ')
	return args
}

// compileWheres assembles a list of predicates, threading a running 1-based
// bind counter n through every placeholder (so IN-expansion and nested groups
// keep $1,$2,... contiguous for dialects that number binds). It recurses for
// nested groups.
func compileWheres(g Grammar, clauses []WhereClause, n *int) (string, []any) {
	var sb strings.Builder
	var args []any

	for i, w := range clauses {
		if i > 0 {
			boolean := w.Boolean
			if boolean == "" {
				boolean = "AND"
			}
			sb.WriteString(" ")
			sb.WriteString(boolean)
			sb.WriteString(" ")
		}

		switch w.Kind {
		case WhereBasic:
			*n++
			sb.WriteString(g.Wrap(w.Column))
			sb.WriteByte(' ')
			sb.WriteString(w.Op)
			sb.WriteByte(' ')
			sb.WriteString(g.Placeholder(*n))
			args = append(args, w.Value)

		case WhereJSON:
			*n++
			sb.WriteString(g.JSONExtract(w.Column, w.Path))
			sb.WriteByte(' ')
			sb.WriteString(w.Op)
			sb.WriteByte(' ')
			sb.WriteString(g.Placeholder(*n))
			args = append(args, w.Value)

		case WhereIn, WhereNotIn:
			// Empty list: emit a constant rather than invalid "IN ()".
			if len(w.Values) == 0 {
				if w.Kind == WhereIn {
					sb.WriteString("1 = 0") // IN nothing -> always false
				} else {
					sb.WriteString("1 = 1") // NOT IN nothing -> always true
				}
				break
			}
			op := "IN"
			if w.Kind == WhereNotIn {
				op = "NOT IN"
			}
			sb.WriteString(g.Wrap(w.Column))
			sb.WriteByte(' ')
			sb.WriteString(op)
			sb.WriteString(" (")
			for j, v := range w.Values {
				if j > 0 {
					sb.WriteString(", ")
				}
				*n++
				sb.WriteString(g.Placeholder(*n))
				args = append(args, v)
			}
			sb.WriteByte(')')

		case WhereNull, WhereNotNull:
			sb.WriteString(g.Wrap(w.Column))
			if w.Kind == WhereNull {
				sb.WriteString(" IS NULL")
			} else {
				sb.WriteString(" IS NOT NULL")
			}

		case WhereBetween, WhereNotBetween:
			op := "BETWEEN"
			if w.Kind == WhereNotBetween {
				op = "NOT BETWEEN"
			}
			sb.WriteString(g.Wrap(w.Column))
			sb.WriteByte(' ')
			sb.WriteString(op)
			sb.WriteByte(' ')
			*n++
			sb.WriteString(g.Placeholder(*n))
			sb.WriteString(" AND ")
			*n++
			sb.WriteString(g.Placeholder(*n))
			args = append(args, w.Values[0], w.Values[1])

		case WhereRaw:
			// Verbatim fragment; carries no binds and consumes no placeholder.
			sb.WriteString(w.Raw)

		case WhereColumn:
			// Column-to-column comparison; both sides wrapped, no bind.
			sb.WriteString(g.Wrap(w.Column))
			sb.WriteByte(' ')
			sb.WriteString(w.Op)
			sb.WriteByte(' ')
			sb.WriteString(g.Wrap(w.Second))

		case WhereExists:
			args = append(args, compileExists(g, &sb, w.Exists, n)...)

		case WhereInSub:
			sub := w.Sub
			sb.WriteString(g.Wrap(w.Column))
			sb.WriteString(" IN (SELECT ")
			sb.WriteString(g.Wrap(sub.Column))
			sb.WriteString(" FROM ")
			sb.WriteString(g.Wrap(sub.Table))
			if len(sub.Wheres) > 0 {
				clause, subArgs := compileWheres(g, sub.Wheres, n)
				sb.WriteString(" WHERE ")
				sb.WriteString(clause)
				args = append(args, subArgs...)
			}
			sb.WriteByte(')')

		case WhereNested:
			sub, subArgs := compileWheres(g, w.Group, n)
			sb.WriteByte('(')
			sb.WriteString(sub)
			sb.WriteByte(')')
			args = append(args, subArgs...)
		}
	}

	return sb.String(), args
}

// compileExists renders a RelationExists into sb, threading the bind counter n
// through the inner predicates (correlation first, then closure constraints) so
// placeholders stay contiguous with the outer query. Returns the bound args in
// emission order. Recurses via compileWheres for nested existence.
func compileExists(g Grammar, sb *strings.Builder, ex *RelationExists, n *int) []any {
	inner := make([]WhereClause, 0, len(ex.On)+len(ex.Wheres))
	inner = append(inner, ex.On...)
	inner = append(inner, ex.Wheres...)

	if ex.CountOp != "" {
		sb.WriteString("(SELECT COUNT(*) FROM ")
		sb.WriteString(g.Wrap(ex.Table))
		args := writeExistsWhere(g, sb, inner, n)
		sb.WriteString(") ")
		sb.WriteString(ex.CountOp)
		sb.WriteByte(' ')
		*n++
		sb.WriteString(g.Placeholder(*n))
		return append(args, ex.CountVal)
	}

	if ex.Not {
		sb.WriteString("NOT ")
	}
	sb.WriteString("EXISTS (SELECT 1 FROM ")
	sb.WriteString(g.Wrap(ex.Table))
	args := writeExistsWhere(g, sb, inner, n)
	sb.WriteByte(')')
	return args
}

// writeExistsWhere appends " WHERE <clauses>" to sb when clauses is non-empty,
// threading n, and returns the bound args.
func writeExistsWhere(g Grammar, sb *strings.Builder, clauses []WhereClause, n *int) []any {
	if len(clauses) == 0 {
		return nil
	}
	clause, args := compileWheres(g, clauses, n)
	sb.WriteString(" WHERE ")
	sb.WriteString(clause)
	return args
}

// GroupedAggregate describes the batched query behind deferred aggregate loading
// (LoadCount/LoadSum/…): one aggregate per key value over a related table.
type GroupedAggregate struct {
	Table     string
	KeyColumn string // grouped/selected key (the join column on the related side)
	Func      string // COUNT | SUM | AVG | MIN | MAX
	Column    string // aggregated column; "" => FN(*)
	Distinct  bool   // FN(DISTINCT column)
	Wheres    []WhereClause
}

// writeAggCall writes "FN(*)", "FN(col)" or "FN(DISTINCT col)".
func writeAggCall(g Grammar, sb *strings.Builder, fn, column string, distinct bool) {
	sb.WriteString(fn)
	sb.WriteByte('(')
	switch {
	case column == "":
		sb.WriteByte('*')
	case distinct:
		sb.WriteString("DISTINCT ")
		sb.WriteString(g.Wrap(column))
	default:
		sb.WriteString(g.Wrap(column))
	}
	sb.WriteByte(')')
}

// CompileGroupedAggregate builds
// "SELECT <key>, <fn>(<col|*>) AS agg FROM <table> WHERE <wheres> GROUP BY <key>".
// Wheres typically carries the parent-key IN list plus constraints/soft-delete.
func CompileGroupedAggregate(g Grammar, q GroupedAggregate) (string, []any) {
	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(g.Wrap(q.KeyColumn))
	sb.WriteString(", ")
	writeAggCall(g, &sb, q.Func, q.Column, q.Distinct)
	sb.WriteString(" AS ")
	sb.WriteString(g.Wrap("agg"))
	sb.WriteString(" FROM ")
	sb.WriteString(g.Wrap(q.Table))

	var args []any
	if len(q.Wheres) > 0 {
		n := 0
		clause, wargs := compileWheres(g, q.Wheres, &n)
		sb.WriteString(" WHERE ")
		sb.WriteString(clause)
		args = wargs
	}

	sb.WriteString(" GROUP BY ")
	sb.WriteString(g.Wrap(q.KeyColumn))
	return sb.String(), args
}

// compileAggregate renders one correlated aggregate subquery as a select column,
// threading n through its correlation/constraint binds. EXISTS uses a portable
// CASE WHEN EXISTS form; the rest are scalar (SELECT fn(col) FROM ...) subqueries.
func compileAggregate(g Grammar, sb *strings.Builder, a AggregateSelect, n *int) []any {
	var args []any
	if a.Func == "EXISTS" {
		sb.WriteString("CASE WHEN EXISTS (SELECT 1 FROM ")
		sb.WriteString(g.Wrap(a.Table))
		args = writeAggWhere(g, sb, a.On, a.Wheres, n)
		sb.WriteString(") THEN 1 ELSE 0 END")
	} else {
		sb.WriteString("(SELECT ")
		writeAggCall(g, sb, a.Func, a.Column, a.Distinct)
		sb.WriteString(" FROM ")
		sb.WriteString(g.Wrap(a.Table))
		args = writeAggWhere(g, sb, a.On, a.Wheres, n)
		sb.WriteByte(')')
	}
	sb.WriteString(" AS ")
	sb.WriteString(g.Wrap(a.Alias))
	return args
}

// writeAggWhere appends " WHERE <on AND wheres>" to sb when present, threading n.
func writeAggWhere(g Grammar, sb *strings.Builder, on, wheres []WhereClause, n *int) []any {
	combined := make([]WhereClause, 0, len(on)+len(wheres))
	combined = append(combined, on...)
	combined = append(combined, wheres...)
	if len(combined) == 0 {
		return nil
	}
	clause, args := compileWheres(g, combined, n)
	sb.WriteString(" WHERE ")
	sb.WriteString(clause)
	return args
}

// wrapQualified wraps a possibly dotted identifier (table.column) part by part,
// using the supplied open/close quote characters.
func wrapQualified(id, open, close string) string {
	if id == "*" {
		return id
	}
	parts := strings.Split(id, ".")
	for i, p := range parts {
		if p == "*" {
			continue
		}
		parts[i] = open + p + close
	}
	return strings.Join(parts, ".")
}
