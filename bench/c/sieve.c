#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
int main(void) {
    int64_t n = 10000000;
    unsigned char* comp = (unsigned char*)calloc((size_t)n + 1, 1);
    int64_t count = 0;
    for (int64_t i = 2; i <= n; i++) {
        if (!comp[i]) {
            count++;
            if (i * i <= n) {
                for (int64_t j = i * i; j <= n; j += i) comp[j] = 1;
            }
        }
    }
    printf("%lld.000000\n", (long long)count);
    free(comp);
    return 0;
}
