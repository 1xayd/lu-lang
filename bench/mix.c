#include <stdio.h>
#include <stdint.h>
int main(void) {
    int64_t s = 0;
    for (int64_t i = 1; i <= 200000000; i++) s = (s * 31 + i) & 0xFFFFFFFF;
    printf("%lld.000000\n", (long long)s);
    return 0;
}
