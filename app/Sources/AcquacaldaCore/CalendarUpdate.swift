// ABOUTME: Copies only the three event fields used by the service from EventKit.
// ABOUTME: Mirrors whole-second overlap and Unicode scalar limits for calendar replacements.

import EventKit
import Foundation

public struct CalendarEvent: Encodable, Sendable, Hashable {
    public let title: String
    public let start, end: Date

    public init(title: String, start: Date, end: Date) {
        self.title = title
        self.start = start
        self.end = end
    }

    public init?(_ event: EKEvent) {
        guard let start = event.startDate, let end = event.endDate, end > start else { return nil }
        self.init(title: event.title ?? "", start: start, end: end)
    }
}

public struct CalendarUpdate: Encodable, Sendable {
    public let from, to: Date
    public let events: [CalendarEvent]

    public init(from: Date, events: [CalendarEvent]) throws {
        let to = from.addingTimeInterval(30 * 86400)
        self.from = from
        self.to = to
        func seconds(_ date: Date) -> Double { floor(date.timeIntervalSince1970) }
        self.events = events.compactMap { event in
            let title = event.title.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !title.isEmpty, seconds(event.start) < seconds(event.end),
                  seconds(event.start) < seconds(to), seconds(event.end) > seconds(from) else { return nil }
            return CalendarEvent(title: String(title.unicodeScalars.prefix(500)), start: event.start, end: event.end)
        }
        guard self.events.count <= 5000 else { throw ClientError.calendarLimit }
    }
}

public struct CalendarChoice: Identifiable, Sendable {
    public let id, name: String
    public init(id: String, name: String) {
        self.id = id
        self.name = name
    }

    public static func resolve(_ saved: String?, among choices: [Self]) -> String? {
        if let saved { return choices.first { $0.id == saved }?.id }
        let family = choices.filter { $0.name == "Family" }
        return family.count == 1 ? family.first?.id : nil
    }
}
