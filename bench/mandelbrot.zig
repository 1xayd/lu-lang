const std = @import("std");
pub fn main() void {
    const size: i64 = 1000;
    var total: i64 = 0;
    var y: i64 = 0;
    while (y < size) : (y += 1) {
        const ci = (@as(f64, @floatFromInt(y)) * 2.0) / @as(f64, @floatFromInt(size)) - 1.0;
        var x: i64 = 0;
        while (x < size) : (x += 1) {
            const cr = (@as(f64, @floatFromInt(x)) * 2.0) / @as(f64, @floatFromInt(size)) - 2.0;
            var zr: f64 = 0.0;
            var zi: f64 = 0.0;
            var iter: i64 = 0;
            while (iter < 100) {
                const zr2 = zr * zr - zi * zi + cr;
                zi = 2.0 * zr * zi + ci;
                zr = zr2;
                if (zr * zr + zi * zi > 4.0) break;
                iter += 1;
            }
            if (iter == 100) total += 1;
        }
    }
    std.debug.print("{d}\n", .{total});
}
