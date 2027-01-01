#include <stdio.h>
#include <stdint.h>
int main(void) {
    int64_t size = 1000, total = 0;
    for (int64_t y = 0; y < size; y++) {
        double ci = ((double)y * 2.0) / (double)size - 1.0;
        for (int64_t x = 0; x < size; x++) {
            double cr = ((double)x * 2.0) / (double)size - 2.0;
            double zr = 0.0, zi = 0.0;
            int64_t iter = 0;
            while (iter < 100) {
                double zr2 = zr * zr - zi * zi + cr;
                zi = 2.0 * zr * zi + ci;
                zr = zr2;
                if (zr * zr + zi * zi > 4.0) break;
                iter++;
            }
            if (iter == 100) total++;
        }
    }
    printf("%lld.000000\n", (long long)total);
    return 0;
}
