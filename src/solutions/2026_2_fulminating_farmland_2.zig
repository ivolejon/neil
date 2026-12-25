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

fn solvePart2(data: []const u8) !u64 {
    var counts: [6]usize = @splat(0);
    var remaining: usize = 0;

    for (data) |byte| {
        if (std.ascii.isWhitespace(byte)) continue;
        const idx = try colorIndex(byte);
        counts[idx] += 1;
        remaining += 1;
    }

    var pos: u8 = 0;
    var total: u64 = 0;

    while (remaining > 0) {
        var step: u8 = 6;
        while (step >= 1) : (step -= 1) {
            const target = (pos + step) % 6;
            if (counts[target] > 0) {
                counts[target] -= 1;
                remaining -= 1;
                total += step;
                pos = target;
                break;
            }
        }
    }

    return total;
}

pub fn solution() !void {
    var arena = std.heap.ArenaAllocator.init(std.heap.page_allocator);
    defer arena.deinit();
    const allocator = arena.allocator();

    const data = try util.readFile(allocator, "src/data/2026_2_fulminating_farmland.txt");
    const total = try solvePart2(data);
    print("Part 2 total distance: {d}\n", .{total});
}
