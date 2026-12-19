package clean

func F() ([]int, []int, map[string]int) {
	items := make([]int, 0)
	filled := []int{1}
	byName := map[string]int{}
	return items, filled, byName
}
