package user

type store struct{}

func Get() int {
	n := once() + tested() + generic(1) + lines30(1)
	n += twice() + twice()
	n += lines31(1) + kept() + recursive(3) + value() + apply(value) + apply(nil)
	return n + Exported() + store{}.method()
}

func once() int { // want `once has only 1 caller; inline it`
	return 1
}

func tested() int { // want `tested has only 1 caller; inline it`
	return 1
}

func generic[T any](v T) T { // want `generic has only 1 caller; inline it`
	return v
}

func lines30(n int) int { // want `lines30 has only 1 caller; inline it`
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	return n
}

func twice() int {
	return 1
}

func unused() int {
	return 1
}

func lines31(n int) int {
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	n++
	return n
}

// helperscan:keep names the rule
func kept() int {
	return 1
}

func recursive(n int) int {
	if n == 0 {
		return 0
	}
	return recursive(n - 1)
}

func value() int {
	return 1
}

func apply(f func() int) int {
	if f == nil {
		return 0
	}
	return f()
}

func Exported() int {
	return 1
}

func (store) method() int {
	return 1
}
