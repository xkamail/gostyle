package sharedsql

import (
	"context"
	"crypto/sha256"

	"github.com/acoshift/pgsql/pgctx"
	"github.com/acoshift/pgsql/pgstmt"
)

const updateResult = // want `updateResult shares SQL across 2 calls; write the SQL inline at each call`
`
	update t
	set status = $2
	where id = $1
`

const activeChannels = // want `activeChannels shares SQL across 2 calls; write the SQL inline at each call`
`coalesce((
	select array_agg(ch) from channels
), '{}')`

const phone = "case when b.id is not null then b.phone else u.phone end" // want `phone shares SQL across 2 calls; write the SQL inline at each call`

// createTables also feeds a checksum, so it is not only SQL.
const createTables = `create table if not exists t (id int)`

const statusPending = "pending"

const onceQuery = `select 1` // want `onceQuery holds SQL for 1 call; write the SQL inline at the call`

// countQuery also feeds a checksum, so it is not only SQL.
const countQuery = `select count(*) from t`

func run(ctx context.Context, b pgstmt.SelectStatement) {
	_, _ = pgctx.Exec(ctx, updateResult, "a", "done")
	_, _ = pgctx.Exec(ctx, updateResult, "b", "done")

	b.Columns("u.id", activeChannels)
	b.Columns("u.name", activeChannels, phone)
	b.Where(func(c pgstmt.Cond) {
		c.ILike(phone, "%0812%")
		c.Eq("status", statusPending)
		c.Eq("kind", statusPending)
	})

	_, _ = pgctx.Exec(ctx, createTables)
	_, _ = pgctx.Exec(ctx, createTables)
	_ = sha256.Sum256([]byte(createTables))

	_, _ = pgctx.Exec(ctx, onceQuery)

	_, _ = pgctx.Exec(ctx, countQuery)
	_ = sha256.Sum256([]byte(countQuery))

	slots := `select count(*) from pg_class` // want `slots shares SQL across 2 calls; write the SQL inline at each call`
	var n int
	_ = pgctx.QueryRow(ctx, slots).Scan(&n)
	_ = pgctx.QueryRow(ctx, slots).Scan(&n)

	q := `select a from t` // want `q holds SQL for 1 call; write the SQL inline at the call`
	_ = pgctx.QueryRow(ctx, q).Scan(&n)

	r := `select a from t`
	r = `select b from t`
	_ = pgctx.QueryRow(ctx, r).Scan(&n)
	_ = pgctx.QueryRow(ctx, r).Scan(&n)
}
