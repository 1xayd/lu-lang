#include <stdio.h>
#include <stdint.h>
int main(void) {
    int64_t i = 0, s = 0;
    while (i < 1000000000) { i++; s += i; }
    printf("%.6f\n", (double)s);
    return 0;
}
