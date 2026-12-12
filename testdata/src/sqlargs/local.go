package sqlargs

import (
	"context"

	"local/pgctx"
)

func localBad(ctx context.Context, id, a string) {
	_, _ = pgctx.Exec(ctx, `
		update t set a = $2
		where id = $1
	`,
		id, a, // want `put each query arg on its own line`
	)
}
