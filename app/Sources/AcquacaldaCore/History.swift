// ABOUTME: Prepares historical samples, missing-data gaps and calendar lanes for Charts.
// ABOUTME: Older points come from replay only where the service cache has no coverage.

import Foundation

struct HistoryReport: Decodable, Sendable {
    struct Point: Decodable, Sendable {
        let at: Date
        let tankC: Double
        let requiredC: Double?
        let on: Bool
        let need: Int
    }
    let end: Date?
    let timeline: [Point]
}

extension Series {
    mutating func fillPrefix(_ report: HistoryReport) {
        guard let end = report.end else { return }
        var cursor = 0
        for i in points.indices {
            let at = points[i].at
            if points[i].shadowTankC != nil || at >= end { break }
            while cursor < report.timeline.count && report.timeline[cursor].at <= at { cursor += 1 }
            guard cursor > 0 else { continue }
            let point = report.timeline[cursor - 1]
            points[i].shadowTankC = point.tankC
            points[i].requiredC = point.requiredC
            points[i].shadowOn = point.on
            points[i].need = point.need
        }
    }

    public var lowNeed: [Range<Date>] {
        var ranges: [Range<Date>] = []
        var start: Date?
        for point in points {
            if point.need == 0 {
                start = start ?? point.at
            } else if let first = start {
                ranges.append(first..<point.at)
                start = nil
            }
        }
        if let start { ranges.append(start..<to) }
        return ranges
    }

    public func segments(_ key: KeyPath<Sample, Double?>) -> [ArraySlice<Sample>] {
        points.split { $0[keyPath: key] == nil }
    }
}

public struct Band: Sendable, Identifiable {
    public let id: Int
    public let lane: Int
    public let start, end: Date
    public let event: CalendarEvent

    public static func layout(_ events: [CalendarEvent], in domain: ClosedRange<Date>) -> [Band] {
        var ends: [Date] = []
        var bands: [Band] = []
        for event in events.sorted(by: { $0.start < $1.start }) {
            let start = max(domain.lowerBound, event.start)
            let end = min(domain.upperBound, event.end)
            guard start < end else { continue }
            let lane = ends.firstIndex { $0 <= start } ?? ends.count
            if lane == ends.count { ends.append(end) } else { ends[lane] = end }
            bands.append(Band(id: bands.count, lane: lane, start: start, end: end, event: event))
        }
        return bands
    }
}
