package pgstmt

type Cond interface {
	Eq(field, value any)
	ILike(field, value any)
}

type SelectStatement interface {
	Columns(col ...any)
	From(table string)
	Where(f func(b Cond))
}
