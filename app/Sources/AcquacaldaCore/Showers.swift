// ABOUTME: Ordinary shower windows and reversible quantity changes from the service.
// ABOUTME: Selects a morning from the agenda without embedding household hours.

import Foundation

public struct ShowerWindow: Decodable, Equatable, Identifiable, Sendable {
    public let start, end: Date
    public let remaining, total: Int
    public var id: Date { start }
}

public struct ShowerChange: Decodable, Identifiable, Sendable {
    public let id: Int
    public let start, end: Date
    public let to: Date?
}

public struct ShowerAgenda: Decodable, Sendable {
    public let windows: [ShowerWindow]
    public let changes: [ShowerChange]

    public func tomorrowMorning(after source: ShowerWindow, now: Date, calendar: Calendar = .current) -> Date? {
        guard let tomorrow = calendar.date(byAdding: .day, value: 1, to: now) else { return nil }
        return windows.first {
            $0.start >= source.end && calendar.isDate($0.start, inSameDayAs: tomorrow)
                && calendar.component(.hour, from: $0.start) < 12 && $0.start <= now.addingTimeInterval(48 * 3600)
        }?.start
    }
}

public struct ChangePlan: Decodable, Sendable {
    public let forecast: Forecast?
    public let id, before, after, target: Int
    public let start, end: Date
    public let to, readyAt: Date?
    public let issue: String?

    public var canConfirm: Bool {
        if to == nil { return issue == nil && target == 0 }
        return target > 0 && (issue == "uncertain" || (issue == nil && readyAt != nil))
    }
}

public enum ShowerSize: Int, CaseIterable, Sendable {
    case quick = 40, standard = 65, long = 85
}

// Keep the interval from when the menu opened, even if a refresh arrives before the tap.
public struct ReportInterval: Equatable, Sendable {
    public let meterCutoff: Date
    public let previousLiters: Int
}

extension Decision {
    public var reportInterval: ReportInterval? {
        let total = reportedLiters ?? 0
        guard !stale, let meterCutoff, tankC != nil, total >= 0, total <= Int.max - ShowerSize.long.rawValue else {
            return nil
        }
        return ReportInterval(meterCutoff: meterCutoff, previousLiters: total)
    }
}
