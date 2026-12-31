import Foundation
import Darwin

/// Directory notifications can wait for close. Track a bounded working set of open
/// logs on the bridge queue and send writes through the normal ingest pipeline.
final class LiveFileWatches {
    private var sources: [String: DispatchSourceFileSystemObject] = [:]
    private var recent: [String] = []
    private let capacity = 16

    func stop() {
        sources.values.forEach { $0.cancel() }
        sources.removeAll()
        recent.removeAll()
    }

    deinit { stop() }

    func observe(_ path: String, queue: DispatchQueue, changed: @escaping @Sendable (String) -> Void) {
        guard [".jsonl", ".ndjson", ".log", ".db", "-wal"].contains(where: path.hasSuffix) else { return }
        if sources[path] != nil {
            touch(path)
            return
        }
        let fd = open(path, O_EVTONLY | O_NOFOLLOW)
        guard fd >= 0 else { return }
        if recent.count >= capacity { sources.removeValue(forKey: recent.removeFirst())?.cancel() }
        let source = DispatchSource.makeFileSystemObjectSource(
            fileDescriptor: fd, eventMask: [.write, .extend, .delete, .rename, .revoke], queue: queue)
        source.setCancelHandler { close(fd) }
        source.setEventHandler { [weak self] in
            guard let self, let active = self.sources[path], active.handle == UInt(fd) else { return }
            if !active.data.intersection([.delete, .rename, .revoke]).isEmpty {
                self.sources.removeValue(forKey: path)?.cancel()
                self.recent.removeAll { $0 == path }
            } else {
                self.touch(path)
            }
            changed(path)
        }
        sources[path] = source
        touch(path)
        source.resume()
    }

    private func touch(_ path: String) {
        recent.removeAll { $0 == path }
        recent.append(path)
    }
}
