// ABOUTME: Tracks continuous outages, stale decisions and shower deficits.
// ABOUTME: Unknown measurements interrupt timers without rearming an already reported episode.

import Foundation

public enum Alert: String, Sendable { case offline, stale, shortage }

public struct Alerts: Sendable {
    private struct Episode: Sendable {
        var since: Date?
        var sent = false

        mutating func triggered(_ active: Bool?, at now: Date, after delay: TimeInterval) -> Bool {
            guard let active else { since = nil; return false }
            guard active else { self = Episode(); return false }
            let start = since ?? now
            since = start
            guard !sent, now.timeIntervalSince(start) >= delay else { return false }
            sent = true
            return true
        }
    }

    private var offline = Episode()
    private var stale = Episode()
    private var shortage = Episode()

    public init() {}

    public mutating func poll(online: Bool, decision: Decision?, now: Date) -> [Alert] {
        var result: [Alert] = []
        if offline.triggered(!online, at: now, after: 300) { result.append(.offline) }
        let current = online ? decision : nil
        if stale.triggered(current?.stale, at: now, after: 0) { result.append(.stale) }
        let short = current.flatMap { decision -> Bool? in
            if decision.stale { return nil }
            if decision.need == 0 { return false }
            return decision.isUncertain ? nil : decision.isShort
        }
        if shortage.triggered(short, at: now, after: 900) { result.append(.shortage) }
        return result
    }
}

extension Alert {
    public var notificationID: String { "acquacalda." + rawValue }
}
