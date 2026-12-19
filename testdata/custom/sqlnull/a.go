package sqlnull

import "database/sql"

func F() any {
	var v sql.Null[string]
	return &v
}
