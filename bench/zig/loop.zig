const std = @import("std");
pub fn main() void {
    var i: i64 = 0;
    var s: i64 = 0;
    while (i < 1000000000) : (i += 1) {
        s += i;
    }
    std.debug.print("{d}\n", .{s});
}
