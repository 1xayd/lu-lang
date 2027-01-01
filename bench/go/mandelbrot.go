package main

import "fmt"

func main() {
	const size = int64(1000)
	var total int64
	for y := int64(0); y < size; y++ {
		ci := (float64(y)*2.0)/float64(size) - 1.0
		for x := int64(0); x < size; x++ {
			cr := (float64(x)*2.0)/float64(size) - 2.0
			zr, zi := 0.0, 0.0
			iter := int64(0)
			for iter < 100 {
				zr2 := zr*zr - zi*zi + cr
				zi = 2.0*zr*zi + ci
				zr = zr2
				if zr*zr+zi*zi > 4.0 {
					break
				}
				iter++
			}
			if iter == 100 {
				total++
			}
		}
	}
	fmt.Printf("%d.000000\n", total)
}
