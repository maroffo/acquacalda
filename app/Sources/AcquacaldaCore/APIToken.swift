// ABOUTME: Reads the service credential again before each loopback request.
// ABOUTME: Verifies the owner, type and permissions without following symbolic links.

import Darwin
import Foundation

enum APIToken {
    static func read(directory: URL) throws -> String {
        let dir = open(directory.path, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
        guard dir >= 0 else { throw ClientError.credential }
        defer { close(dir) }
        var info = stat()
        guard fstat(dir, &info) == 0, info.st_uid == geteuid(),
              info.st_mode == S_IFDIR | 0o700 else { throw ClientError.credential }

        let file = openat(dir, "token", O_RDONLY | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC)
        guard file >= 0 else { throw ClientError.credential }
        defer { close(file) }
        guard fstat(file, &info) == 0, info.st_uid == geteuid(), info.st_nlink == 1,
              info.st_mode == S_IFREG | 0o600, info.st_size == 65 else { throw ClientError.credential }
        var bytes = [UInt8](repeating: 0, count: 66)
        let count = bytes.withUnsafeMutableBytes { Darwin.read(file, $0.baseAddress, $0.count) }
        guard count == 65, bytes[64] == 10,
              bytes.prefix(64).allSatisfy({ (48...57).contains($0) || (97...102).contains($0) })
        else { throw ClientError.credential }
        return String(decoding: bytes.prefix(64), as: UTF8.self)
    }
}
