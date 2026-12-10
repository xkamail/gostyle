package storage

func Get() int {
	return once()
}

func once() int {
	return 1
}
