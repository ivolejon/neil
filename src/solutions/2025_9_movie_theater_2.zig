const std = @import("std");
const Allocator = std.mem.Allocator;
const util = @import("advent_of_code");
const print = std.debug.print;
const Vec2 = @Vector(2, i64);

const Data = struct {
    tiles: std.ArrayList(Vec2) = .empty,
};

fn loadData(alloc_: Allocator) !Data {
    const input = try util.readFile(alloc_, "src/data/2025_9_movie_theater.txt");
    defer alloc_.free(input);
    const content = std.mem.trimEnd(u8, input, "\n");

    var data: Data = .{};
    errdefer data.tiles.deinit(alloc_);
    var rows = std.mem.splitSequence(u8, content, "\n");
    while (rows.next()) |row| {
        var components = std.mem.tokenizeScalar(u8, row, ',');
        try data.tiles.append(alloc_, .{
            try std.fmt.parseInt(i32, components.next().?, 10),
            try std.fmt.parseInt(i32, components.next().?, 10),
        });
    }

    return data;
}

const TPair = struct {
    a: usize,
    b: usize,
    c: u64,

    pub fn compare(ctx_: @TypeOf(.{}), lhs: TPair, rhs: TPair) bool {
        _ = ctx_;
        return lhs.c > rhs.c;
    }
};

fn maxArea(allocator: Allocator, tiles: []const Vec2) !u64 {
    if (tiles.len < 2) return 0;

    var bounds: std.ArrayList(TPair) = .empty;
    defer bounds.deinit(allocator);
    for (tiles, 0..) |s, i| {
        for (i + 1..tiles.len) |j| {
            const span = @abs(tiles[j] - s);
            try bounds.append(allocator, .{
                .a = i,
                .b = j,
                .c = (span[0] + 1) * (span[1] + 1),
            });
        }
    }
    std.mem.sort(TPair, bounds.items, .{}, TPair.compare);

    const one: Vec2 = @splat(1);
    candidate: for (bounds.items) |b| {
        const s = tiles[b.a];
        const o = tiles[b.b];
        const min = @min(s, o) + one;
        const max = @max(s, o) - one;
        for (tiles, 0..) |p1, i| {
            const p2 = tiles[(i + 1) % tiles.len];
            const outside = @reduce(.Or, @max(p1, p2) < min) or @reduce(.Or, @min(p1, p2) > max);
            if (!outside) continue :candidate;
        }
        return b.c;
    }
    return 0;
}

test "movie theater example" {
    const tiles = [_]Vec2{
        .{ 7, 1 }, .{ 11, 1 }, .{ 11, 7 }, .{ 9, 7 },
        .{ 9, 5 }, .{ 2, 5 },  .{ 2, 3 },  .{ 7, 3 },
    };
    try std.testing.expectEqual(@as(u64, 24), try maxArea(std.testing.allocator, &tiles));
}

pub fn solution() !void {
    const allocator = std.heap.page_allocator;
    var data = try loadData(allocator);
    defer data.tiles.deinit(allocator);
    print("Hej, max area is {d}\n", .{try maxArea(allocator, data.tiles.items)});
}
