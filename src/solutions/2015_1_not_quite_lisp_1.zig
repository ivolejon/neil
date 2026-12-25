const std = @import("std");
const print = std.debug.print;
const util = @import("advent_of_code");

pub fn finalFloor(input: []const u8) i32 {
    var floor: i32 = 0;
    for (input) |byte| {
        if (byte == '(') {
            floor += 1;
        } else if (byte == ')') {
            floor -= 1;
        }
    }
    return floor;
}

pub fn solution() !void {
    const data = try util.readFile(std.heap.page_allocator, "src/data/2015_1_not_quite_lisp.txt");
    print("Final floor: {d}\n", .{finalFloor(data)});
}

test "finalFloor" {
    try std.testing.expectEqual(@as(i32, 0), finalFloor("(())"));
    try std.testing.expectEqual(@as(i32, 3), finalFloor("(()(()("));
}
