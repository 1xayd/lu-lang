package main

import "fmt"

func main() {
	var s int64
	for i := int64(1); i <= 200000000; i++ {
		s = (s*31 + i) & 0xFFFFFFFF
	}
	fmt.Printf("%d.000000\n", s)
}
