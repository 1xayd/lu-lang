const std = @import("std");
pub fn main() !void {
    const n: usize = 10000000;
    const alloc = std.heap.page_allocator;
    const comp = try alloc.alloc(bool, n + 1);
    defer alloc.free(comp);
    @memset(comp, false);
    var count: usize = 0;
    var i: usize = 2;
    while (i <= n) : (i += 1) {
        if (!comp[i]) {
            count += 1;
            if (i * i <= n) {
                var j: usize = i * i;
                while (j <= n) : (j += i) comp[j] = true;
            }
        }
    }
    std.debug.print("{d}\n", .{count});
}
