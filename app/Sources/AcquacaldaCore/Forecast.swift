// ABOUTME: Models a dry-run forecast and a proposed alternative on the same horizon.
// ABOUTME: Preserves exact decision boundaries when looking up samples and heating windows.

import Foundation

public struct Forecast: Decodable, Sendable {
    public let from, to: Date
    public let issue: String?
    public let current, proposed: Scenario?

    public var costChange: Double? {
        guard let current, let proposed else { return nil }
        return proposed.eur - current.eur
    }
}

public struct Scenario: Decodable, Sendable {
    public let points: [ForecastPoint]
    public let kwh, eur: Double

    public func sample(at date: Date) -> ForecastPoint? {
        points.last { $0.at <= date }
    }

    public var heating: [DateInterval] {
        var result: [DateInterval] = []
        var start: Date?
        for point in points {
            if point.on {
                if start == nil { start = point.at }
            } else if let from = start {
                result.append(DateInterval(start: from, end: point.at))
                start = nil
            }
        }
        if let start, let end = points.last?.at, start < end {
            result.append(DateInterval(start: start, end: end))
        }
        return result
    }
}

public struct ForecastPoint: Decodable, Identifiable, Sendable {
    public var id: Date { at }
    public let at: Date
    public let tankC, eur: Double
    public let showers: Double?
    public let need: Int
    public let needReason, reason: String
    public let on: Bool
}
