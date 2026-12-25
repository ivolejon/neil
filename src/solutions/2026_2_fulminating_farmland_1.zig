const std = @import("std");
const print = std.debug.print;
const util = @import("advent_of_code");

fn colorIndex(byte: u8) !u8 {
    return switch (byte) {
        'r' => 0,
        'o' => 1,
        'y' => 2,
        'g' => 3,
        'b' => 4,
        'v' => 5,
        else => error.InvalidColor,
    };
}

pub fn solution() !void {
    var arena = std.heap.ArenaAllocator.init(std.heap.page_allocator);
    defer arena.deinit();
    const allocator = arena.allocator();

    const data = try util.readFile(allocator, "src/data/2026_2_fulminating_farmland.txt");

    var pos: u8 = 0; // startar på 'r'
    var total: u64 = 0;

    for (data) |byte| {
        if (std.ascii.isWhitespace(byte)) continue;

        const target = try colorIndex(byte);
        const step: u8 = if (target > pos)
            target - pos
        else
            target + 6 - pos;

        total += step;
        pos = target;
    }

    print("Total distance: {d}\n", .{total});
}
