package sqlstyle

import (
	"context"

	"github.com/acoshift/pgsql/pgctx"
)

func f(ctx context.Context, id string) {
	_, _ = pgctx.Exec(ctx, `delete from t where id = $1`, id)
	_, _ = pgctx.Exec(ctx, `delete from t where a = 'set values limit'`, id)
	_, _ = pgctx.Exec(ctx, `
		update t
		set a = 1
		where id = $1
	`, id)
	_, _ = pgctx.Exec(ctx, `update t set a = 1 where id = $1`, id)                           // want `SQL with more than 2 clauses must be multi-line`
	_, _ = pgctx.Exec(ctx, `insert into t (id) values ($1) on conflict (id) do nothing`, id) // want `SQL with more than 2 clauses must be multi-line`
	_, _ = pgctx.Exec(ctx, "delete from t")                                                  // want `SQL must be a backtick string`
	_, _ = pgctx.Exec(ctx, `DELETE from t`)                                                  // want `SQL keywords must be lowercase`
}
