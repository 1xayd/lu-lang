package main

import "fmt"

func main() {
	const n = 10000000
	comp := make(map[int64]bool)
	var count int64
	for i := int64(2); i <= n; i++ {
		if !comp[i] {
			count++
			if i*i <= n {
				for j := i * i; j <= n; j += i {
					comp[j] = true
				}
			}
		}
	}
	fmt.Printf("%d.000000\n", count)
}
