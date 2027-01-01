package main

import "fmt"

func main() {
	var i, s int64
	for i < 1000000000 {
		i++
		s += i
	}
	fmt.Printf("%d.000000\n", s)
}
