// ABOUTME: Codable projections of the dry-run API used by the app.
// ABOUTME: Missing measurements and non-finite model values stay distinct from zero.

import Foundation

public struct Status: Decodable, Sendable {
    public let mode: String
    public let trial: Trial?

    public struct Trial: Decodable, Sendable {
        public let phase: String
        public let note: String?
        public let started, end: Date?
    }

    public var canStop: Bool { trial?.phase == "waiting" || trial?.phase == "active" }
    public var canCommand: Bool {
        if mode == "dry-run" { return trial == nil || trial?.phase == "finished" || trial?.phase == "waiting" }
        return mode == "live" && trial?.phase == "active" && (trial?.end ?? .distantPast) > now
    }

    public var badge: String {
        switch trial?.phase {
        case "waiting": "IN ATTESA"
        case "active": trial?.note == "gap" ? "SOSPESA" : "PROVA LIVE"
        case "returning": "ARRESTO"
        default: mode == "dry-run" ? "DRY RUN" : "VERIFICA"
        }
    }

    public let now: Date
    public let atHome: HomeSetting?
    public let extra: ExtraReservation?
    public let evaluation: Evaluation?
    public let plug: Plug?
    public let today: Energy

    public struct Plug: Decodable, Sendable {
        public let on: Bool
        public let powerW: Double?
    }

    public struct Energy: Decodable, Sendable {
        public let kwh, eur: Double?
    }

    public struct Evaluation: Decodable, Sendable {
        public let decision: Decision?
        public let message: String?
        public let stale: Bool
    }
}

// A civil date must not move to the previous day when encoded near local midnight.
public struct HomeSetting: Codable, Equatable, Sendable {
    public let on: Bool
    public let through: String?

    public init(on: Bool, through date: Date? = nil, timeZone: TimeZone = .current) {
        self.on = on
        through = date.map { Self.format(timeZone).string(from: $0) }
    }

    public func lastDay(timeZone: TimeZone = .current) -> Date? {
        through.flatMap { Self.format(timeZone).date(from: $0) }
    }

    private static func format(_ zone: TimeZone) -> DateFormatter {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.calendar = Calendar(identifier: .gregorian)
        formatter.timeZone = zone
        formatter.dateFormat = "yyyy-MM-dd"
        return formatter
    }
}

public struct Decision: Decodable, Sendable {
    public let at: Date
    public let meterCutoff: Date?
    public let reportedLiters: Int?
    public let on, stale: Bool
    private let uncertain: Bool?
    public let uncertainty: String?
    public var isUncertain: Bool { uncertain ?? (uncertainty != nil) }
    public let reason, needReason: String
    public let need: Int
    public let showers, tankC, requiredC, inletC, targetC: Double?

    public var isShort: Bool {
        !isUncertain && need > 0 && (showers ?? .infinity) < Double(need)
    }
}

public struct Series: Decodable, Sendable {
    public let from, to: Date
    public let stepSeconds: Int
    public let warnings: [String]?
    public var points: [Sample]
}

public struct Sample: Decodable, Sendable, Identifiable {
    public var id: Date { at }
    public let at: Date
    public let powerW, outdoorC, cloudCover, precipitation: Double?
    public var shadowTankC, requiredC: Double?
    public var shadowOn: Bool?
    public var need: Int?
    public let needReason: String?
}

public struct Daily: Decodable, Sendable {
    public let days: [Day]
    public let approximate: Bool
}

public struct Day: Decodable, Sendable, Identifiable {
    public var id: Date { day }
    public let day: Date
    public let realKwh, realEur, shadowKwh, shadowEur, baselineKwh, savedKwh, savedEur: Double?
}

public enum Indicator: Sendable { case normal, stale, uncertain, shortage }

extension Decision {
    public var indicator: Indicator {
        if stale { return .stale }
        if isUncertain { return .uncertain }
        return isShort ? .shortage : .normal
    }
}

public struct ExtraReservation: Decodable, Sendable {
    public let start, end: Date
    public let count, target: Int
}

public struct ExtraPlan: Decodable, Sendable {
    public let forecast: Forecast?
    public let start, end: Date
    public let count, target, heatingMinutes: Int
    public let total: Int?
    public let extraEur: Double
    public let readyAt: Date?
    public let issue: String?

    public var canReserve: Bool {
        issue == "uncertain" || (issue == nil && readyAt != nil)
    }
}
