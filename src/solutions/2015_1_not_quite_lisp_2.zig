const std = @import("std");
const print = std.debug.print;
const util = @import("advent_of_code");

pub fn basementPosition(input: []const u8) ?usize {
    var floor: i32 = 0;
    for (input, 0..) |byte, index| {
        if (byte == '(') {
            floor += 1;
        } else if (byte == ')') {
            floor -= 1;
            if (floor == -1) return index + 1;
        }
    }
    return null;
}

pub fn solution() !void {
    const data = try util.readFile(std.heap.page_allocator, "src/data/2015_1_not_quite_lisp.txt");
    if (basementPosition(data)) |position| {
        print("Causes him to enter the basement: {d}\n", .{position});
    } else {
        print("No basement reached\n", .{});
    }
}

test "basementPosition" {
    try std.testing.expectEqual(@as(?usize, 1), basementPosition(")"));
    try std.testing.expectEqual(@as(?usize, 5), basementPosition("()())"));
    try std.testing.expectEqual(@as(?usize, null), basementPosition("((("));
}
