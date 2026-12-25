//! By convention, root.zig is the root source file when making a library.
const std = @import("std");

pub fn readFile(allocator: std.mem.Allocator, path: []const u8) ![]const u8 {
    var threaded: std.Io.Threaded = .init_single_threaded;
    return std.Io.Dir.cwd().readFileAlloc(threaded.io(), path, allocator, .unlimited);
}
