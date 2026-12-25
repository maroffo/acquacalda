// ABOUTME: Offline tests for HTTP payloads, calendar limits and notification episodes.
// ABOUTME: All responses, times and event data are synthetic.

import Foundation
import Testing
@testable import AcquacaldaCore

private let instant = Date(timeIntervalSince1970: 0)
private let stamp = "1970-01-01T00:00:00Z"

private func decision(stale: Bool = false, need: Int = 2, showers: String = "1.99") throws -> Decision {
    try Client.decode(Decision.self, from: Data("""
        {"at":"\(stamp)","reason":"base","on":false,"tank_c":null,"required_c":null,
         "need":\(need),"showers":\(showers),"need_reason":"base","stale":\(stale)}
        """.utf8))
}

@Test func payloads() throws {
    let status = try Client.decode(Status.self, from: Data("""
        {"now":"1970-01-01T01:00:00.123456789+01:00","mode":"dry-run","plug":null,
        "evaluation":{"stale":false,"enough_data":false,"decision":null},"today":{"kwh":0,"eur":0}}
        """.utf8))
    #expect(abs(status.now.timeIntervalSince1970 - 0.123) < 0.001)
    #expect(status.evaluation?.decision == nil)
    #expect(try decision().isShort)
    #expect(try !decision(showers: "null").isShort)
    #expect(try !decision(need: 0).isShort)
    let series = try Client.decode(Series.self, from: Data("""
        {"from":"\(stamp)","to":"1970-01-02T00:00:00Z","step_seconds":300,
        "points":[{"at":"\(stamp)","need":0,"need_reason":"base","power_w":null,"shadow_tank_c":62.1}]}
        """.utf8))
    #expect(series.points.first?.shadowTankC == 62.1)
    #expect(series.points.first?.need == 0)
    #expect(series.points.first?.powerW == nil)
    let daily = try Client.decode(Daily.self, from: Data("""
        {"days":[{"day":"\(stamp)","saved_eur":-0.01,"real_kwh":null,"shadow_eur":1.1}],"approximate":true}
        """.utf8))
    #expect(daily.days.first?.savedEur == -0.01)
    #expect(daily.days.first?.realKwh == nil)
}

@Test func requests() async throws {
    let client = Client(token: { String(repeating: "a", count: 64) }) { request in
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer " + String(repeating: "a", count: 64))
        let url = try #require(request.url)
        #expect(url.port == 8765)
        switch url.path {
        case "/v1/settings/at-home":
            #expect(request.httpMethod == "PUT")
            #expect(request.httpBody == Data(#"{"on":true}"#.utf8))
            return (Data(#"{"on":true}"#.utf8), 200)
        case "/v1/heat-now":
            #expect(request.httpMethod == "POST")
            return (Data(#"{"error":"x"}"#.utf8), 503)
        case "/v1/calendar":
            let body = try #require(request.httpBody)
            let json = try #require(JSONSerialization.jsonObject(with: body) as? [String: Any])
            #expect(json["from"] as? String == stamp)
            #expect((json["events"] as? [Any])?.count == 0)
            return (Data(#"{"events":0}"#.utf8), 200)
        default:
            #expect(url.path == "/v1/series")
            #expect(url.query?.contains("step=5m") == true)
            #expect(url.query?.contains("from=1970") == true)
            return (Data(), 403)
        }
    }
    try await client.setAtHome(true)
    #expect(try await client.push(CalendarUpdate(from: instant, events: [])) == 0)
    await #expect(throws: ClientError.http(503)) { try await client.heatNow() }
    await #expect(throws: ClientError.http(403)) {
        try await client.series(from: instant, to: instant.addingTimeInterval(600), step: "5m")
    }
}

@Test func calendarLimits() throws {
    let end = instant.addingTimeInterval(60)
    let event = CalendarEvent(title: " " + String(repeating: "🌊", count: 501), start: instant.addingTimeInterval(-1), end: end)
    let update = try CalendarUpdate(from: instant, events: [
        event, CalendarEvent(title: " ", start: instant, end: end),
        CalendarEvent(title: "0", start: instant, end: instant.addingTimeInterval(0.5)),
        CalendarEvent(title: "1", start: instant.addingTimeInterval(-60), end: instant)
    ])
    #expect(update.events.count == 1)
    #expect(update.events.first?.title.unicodeScalars.count == 500)
    #expect(update.events.first?.start == event.start)
    #expect(update.to.timeIntervalSince(instant) == 30 * 86400)
    #expect(throws: ClientError.calendarLimit) {
        try CalendarUpdate(from: instant, events: Array(repeating: event, count: 5001))
    }
}

@Test func alertEpisodes() throws {
    var alerts = Alerts()
    func poll(_ seconds: Double, _ decision: Decision? = nil, online: Bool = true) -> [Alert] {
        alerts.poll(online: online, decision: decision, now: instant.addingTimeInterval(seconds))
    }
    let short = try decision()
    let stale = try decision(stale: true)
    #expect(poll(0, online: false).isEmpty)
    #expect(poll(299, online: false).isEmpty)
    #expect(poll(300, online: false) == [.offline])
    #expect(poll(360, online: false).isEmpty)
    #expect(poll(390, stale) == [.stale])
    #expect(poll(420, stale).isEmpty)
    #expect(poll(450, online: false).isEmpty)
    #expect(poll(480, stale).isEmpty)
    #expect(poll(510, short).isEmpty)
    #expect(poll(1409, short).isEmpty)
    #expect(try poll(1410, decision(need: 0)).isEmpty)
    #expect(poll(1500, short).isEmpty)
    #expect(poll(2400, short) == [.shortage])
    #expect(poll(2500, short).isEmpty)
    #expect(poll(2600, stale) == [.stale])
    #expect(poll(2700, online: false).isEmpty)
    #expect(poll(3000, online: false) == [.offline])
}

@Test func menuPriority() throws {
    #expect(try decision(stale: true).indicator == .stale)
    #expect(try decision().indicator == .shortage)
    #expect(try decision(need: 0).indicator == .normal)
    #expect(try decision(showers: "2").indicator == .normal)
}

@Test func historyGapsAndBands() throws {
    var series = try Client.decode(Series.self, from: Data("""
        {"from":"\(stamp)","to":"1970-01-01T00:19:00Z","step_seconds":300,"points":[
        {"at":"\(stamp)","power_w":1},
        {"at":"1970-01-01T00:05:00Z","power_w":null,"need":0,"shadow_tank_c":45},
        {"at":"1970-01-01T00:10:00Z","power_w":2,"need":0},
        {"at":"1970-01-01T00:15:00Z","need":2}]}
        """.utf8))
    let report = try Client.decode(HistoryReport.self, from: Data("""
        {"end":"1970-01-01T00:10:00Z","timeline":[
        {"at":"\(stamp)","tank_c":70,"required_c":null,"on":true,"need":0}]}
        """.utf8))
    series.fillPrefix(report)
    #expect(series.points[0].shadowTankC == 70)
    #expect(series.points[1].shadowTankC == 45)
    #expect(series.lowNeed == [instant..<instant.addingTimeInterval(900)])
    #expect(series.segments(\.powerW).map(\.count) == [1, 1])
}

@Test func overlappingCalendarBands() {
    func event(_ a: Double, _ b: Double) -> CalendarEvent {
        CalendarEvent(title: "", start: instant.addingTimeInterval(a), end: instant.addingTimeInterval(b))
    }
    let bands = Band.layout([event(9, 20), event(-1, 10), event(10, 25)], in: instant...instant.addingTimeInterval(21))
    #expect(bands.map(\.lane) == [0, 1, 0])
    #expect(bands.first?.start == instant)
    #expect(bands.last?.end == instant.addingTimeInterval(21))
}

@Test func calendarSelection() {
    let choices = [CalendarChoice(id: "0", name: "0"), CalendarChoice(id: "1", name: "Family")]
    #expect(CalendarChoice.resolve(nil, among: choices) == "1")
    #expect(CalendarChoice.resolve("0", among: choices) == "0")
    #expect(CalendarChoice.resolve("2", among: choices) == nil)
    #expect(CalendarChoice.resolve(nil, among: [choices[0]]) == nil)
    #expect(CalendarChoice.resolve(nil, among: choices + [CalendarChoice(id: "3", name: "Family")]) == nil)
}

@Test func unknownInterruptsTheShortageTimer() throws {
    var alerts = Alerts()
    let short = try decision()
    func poll(_ seconds: Double, _ decision: Decision?) -> [Alert] {
        alerts.poll(online: true, decision: decision, now: instant.addingTimeInterval(seconds))
    }
    #expect(poll(0, short).isEmpty)
    #expect(poll(890, nil).isEmpty)
    #expect(poll(900, short).isEmpty)
    #expect(poll(1800, short) == [.shortage])
    #expect(poll(1810, nil).isEmpty)
    #expect(poll(1830, short).isEmpty)
    #expect(poll(2800, short).isEmpty)
    #expect(try poll(2830, decision(showers: "3")).isEmpty)
    #expect(poll(2900, short).isEmpty)
    #expect(poll(3800, short) == [.shortage])
    #expect(Alert.shortage.notificationID != Alert.stale.notificationID)
}

@Test func acknowledgedOverrideAndCalendar() async throws {
    let client = Client(token: { String(repeating: "a", count: 64) }) { request in
        if request.url?.path == "/v1/heat-now" {
            return (Data(#"{"start":"1970-01-01T00:00:00Z","end":"1970-01-01T02:00:00Z","source":"app"}"#.utf8), 200)
        }
        let body = try #require(request.httpBody)
        let json = try #require(JSONSerialization.jsonObject(with: body) as? [String: Any])
        let events = try #require(json["events"] as? [[String: String]])
        #expect(events.count == 1)
        #expect(events.first == ["title": "0", "start": stamp, "end": "1970-01-01T00:01:00Z"])
        return (Data(#"{"events":1}"#.utf8), 200)
    }
    let event = CalendarEvent(title: "0", start: instant, end: instant.addingTimeInterval(60))
    #expect(try await client.push(CalendarUpdate(from: instant, events: [event])) == 1)
    #expect(try await client.heatNow() == instant.addingTimeInterval(7200))
}

@Test func incompleteCalendarAcknowledgementAndByteLimit() async throws {
    let client = Client(token: { String(repeating: "a", count: 64) }) { _ in (Data(#"{"events":0}"#.utf8), 200) }
    let event = CalendarEvent(title: String(repeating: "🌊", count: 500), start: instant,
                              end: instant.addingTimeInterval(60))
    await #expect(throws: ClientError.invalidReply) {
        try await client.push(CalendarUpdate(from: instant, events: [event]))
    }
    await #expect(throws: ClientError.calendarLimit) {
        try await client.push(CalendarUpdate(from: instant, events: Array(repeating: event, count: 600)))
    }
}

@Test func uncertainReserveInterruptsShortage() throws {
    let uncertain = try Client.decode(Decision.self, from: Data("""
        {"at":"\(stamp)","reason":"base","on":false,"stale":false,"showers":1,
         "need":2,"need_reason":"base","uncertain":true,"uncertainty":"heating"}
        """.utf8))
    #expect(uncertain.indicator == .uncertain)
    #expect(uncertain.uncertainty == "heating")
    #expect(!uncertain.isShort)
    #expect(try !decision().isUncertain)
    var alerts = Alerts()
    let short = try decision()
    func poll(_ seconds: Double, _ d: Decision) -> [Alert] {
        alerts.poll(online: true, decision: d, now: instant.addingTimeInterval(seconds))
    }
    #expect(poll(0, short).isEmpty)
    #expect(poll(900, uncertain).isEmpty)
    #expect(poll(1800, uncertain).isEmpty)
    #expect(poll(1830, short).isEmpty)
    #expect(poll(2730, short) == [.shortage])
    #expect(poll(2760, uncertain).isEmpty)
    #expect(poll(2790, short).isEmpty)
    #expect(poll(3690, short).isEmpty)
}

@Test func staleTakesPrecedenceOverUncertainty() throws {
    let d = try Client.decode(Decision.self, from: Data("""
        {"at":"\(stamp)","reason":"base","on":false,"stale":true,"need":2,
         "need_reason":"base","uncertain":true,"uncertainty":"off"}
        """.utf8))
    #expect(d.isUncertain)
    #expect(d.indicator == .stale)
}

@Test func privateAPICredential() async throws {
    let fm = FileManager.default
    let directory = fm.temporaryDirectory.appending(path: UUID().uuidString)
    let file = directory.appending(path: "token")
    try fm.createDirectory(at: directory, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
    defer { try? fm.removeItem(at: directory) }
    let client = Client(token: { try APIToken.read(directory: directory) }) { request in
        let expected = request.httpMethod == "GET" ? "a" : "b"
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer " + String(repeating: expected, count: 64))
        #expect(request.url?.query == nil)
        return (Data(), 401)
    }
    await #expect(throws: ClientError.credential) { try await client.status() }
    func write(_ value: String) throws {
        try Data(value.utf8).write(to: file)
        try fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
    }
    let first = String(repeating: "a", count: 64)
    for invalid in ["", first, first+"\nextra", String(repeating: "x", count: 64)+"\n", first+"\r\n"] {
        try write(invalid)
        await #expect(throws: ClientError.credential) { try await client.status() }
    }
    try write(first + "\n")
    await #expect(throws: ClientError.http(401)) { try await client.status() }
    try write(String(repeating: "b", count: 64) + "\n")
    await #expect(throws: ClientError.http(401)) { try await client.heatNow() }
    try fm.setAttributes([.posixPermissions: 0o644], ofItemAtPath: file.path)
    await #expect(throws: ClientError.credential) { try await client.status() }
    try write(first + "\n")
    try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: directory.path)
    await #expect(throws: ClientError.credential) { try await client.status() }
    try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directory.path)
    let other = directory.appending(path: "original")
    try fm.moveItem(at: file, to: other)
    try fm.createSymbolicLink(at: file, withDestinationURL: other)
    await #expect(throws: ClientError.credential) { try await client.status() }
}

@Test func distinguishesAuthenticationFromOutage() {
    #expect(ClientError.credential.isAuthenticationFailure)
    #expect(ClientError.http(401).isAuthenticationFailure)
    #expect(!ClientError.http(503).isAuthenticationFailure)
    #expect(!ClientError.calendarLimit.isAuthenticationFailure)
}

@Test func extraShowerRequests() async throws {
    let client = Client(token: { String(repeating: "a", count: 64) }) { request in
        let body = try #require(request.httpBody)
        let json = try #require(JSONSerialization.jsonObject(with: body) as? [String: Any])
        let preview = request.httpMethod == "POST"
        #expect(request.url?.query == (preview ? "forecast=24h" : nil))
        #expect(request.url?.path == (preview ? "/v1/extra-showers/preview" : "/v1/extra-showers"))
        #expect(request.value(forHTTPHeaderField: "Authorization") != nil)
        if json["count"] as? Int == 0 {
            #expect(request.httpMethod == "PUT" && json.count == 1)
            return (Data(#"{"count":0}"#.utf8), 200)
        }
        #expect(json["count"] as? Int == 1)
        if preview { #expect(json["at"] as? String == stamp) }
        else { #expect(json["at"] == nil && request.httpMethod == "PUT") }
        return (Data("""
          {"created":"\(stamp)","start":"\(stamp)","end":"1970-01-01T02:00:00Z",
           "count":1,"target":3,"ready_at":"1970-01-01T00:30:00Z","heating_minutes":30,"extra_eur":0.2}
          """.utf8), 200)
    }
    let p = try await client.extraShowers(count: 1, at: instant, preview: true)
    #expect(p.canReserve && p.heatingMinutes == 30 && p.extraEur == 0.2)
    #expect(p.readyAt == instant.addingTimeInterval(1800))
    let booked = try await client.extraShowers(count: 1, at: nil, preview: false)
    #expect(booked.target == 3 && booked.end.timeIntervalSince(booked.start) == 7200)
    try await client.cancelExtra()
    await #expect(throws: ClientError.invalidReply) { try await client.extraShowers(count: 3, at: nil, preview: false) }
}

@Test func extraStatusAndCapacity() throws {
    let status = try Client.decode(Status.self, from: Data("""
        {"now":"\(stamp)","today":{},"mode":"dry-run","extra":{"created":"\(stamp)",
        "start":"\(stamp)","end":"1970-01-01T02:00:00Z","count":1,"target":2}}
        """.utf8))
    #expect(status.extra?.target == 2)
    for reason in ["stale", "capacity", "timeout", "uncertain"] {
        let p = try Client.decode(ExtraPlan.self, from: Data("""
          {"start":"\(stamp)","end":"1970-01-01T02:00:00Z","count":2,"target":4,
           "issue":"\(reason)","ready_at":null,"heating_minutes":0,"extra_eur":0}
          """.utf8))
        #expect(p.canReserve == (reason == "uncertain"))
        #expect(p.readyAt == nil)
    }
}

@Test func atHomeLocalDate() async throws {
    let rome = try #require(TimeZone(identifier: "Europe/Rome"))
    let date = try Date.ISO8601FormatStyle().parse("2030-03-30T23:00:00Z")
    let setting = HomeSetting(on: true, through: date, timeZone: rome)
    #expect(setting.through == "2030-03-31")
    #expect(setting.lastDay(timeZone: rome) == date)
    let status = try Client.decode(Status.self, from: Data("""
        {"now":"2030-03-30T23:00:00Z","mode":"dry-run","today":{},
         "at_home":{"on":true,"through":"2030-03-31"}}
        """.utf8))
    #expect(status.atHome == setting)
    let client = Client(token: { String(repeating: "a", count: 64) }) { request in
        #expect(request.url?.path == "/v1/settings/at-home")
        #expect(request.httpMethod == "PUT")
        let data = try #require(request.httpBody)
        #expect(try JSONDecoder().decode(HomeSetting.self, from: data) == setting)
        return (data, 200)
    }
    try await client.setAtHome(setting)
    let missing = Client(token: { String(repeating: "a", count: 64) }) { _ in
        (Data(#"{"on":true}"#.utf8), 200)
    }
    await #expect(throws: ClientError.invalidReply) { try await missing.setAtHome(setting) }
    #expect(HomeSetting(on: true).through == nil)
    #expect(HomeSetting(on: false).lastDay() == nil)
}

@Test func completedShowers() async throws {
    func reading(_ total: Int? = nil, stale: Bool = false) throws -> Decision {
        let reported = total.map { #","reported_liters":\#($0)"# } ?? ""
        return try Client.decode(Decision.self, from: Data("""
            {"at":"\(stamp)","reason":"base","on":false,"tank_c":60,"need":1,"need_reason":"base",
             "stale":\(stale),"uncertainty":"heating","meter_cutoff":"\(stamp)"\(reported)}
            """.utf8))
    }
    #expect(try decision().reportInterval == nil)
    #expect(try reading(stale: true).reportInterval == nil)
    #expect(try reading().reportInterval?.previousLiters == 0)
    let interval = try #require(try reading(40).reportInterval)
    #expect(interval.meterCutoff == instant)
    #expect(try reading(105).reportInterval != interval)
    #expect(ShowerSize.allCases.map(\.rawValue) == [40, 65, 85])
    for size in ShowerSize.allCases {
        let total = 40 + size.rawValue
        let client = Client(token: { String(repeating: "a", count: 64) }) { request in
            #expect(request.httpMethod == "PUT")
            #expect(request.url?.path == "/v1/completed-showers")
            let data = try #require(request.httpBody)
            let json = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
            #expect(json["meter_cutoff"] as? String == stamp)
            #expect(json["previous_liters"] as? Int == 40)
            #expect(json["liters"] as? Int == size.rawValue)
            return (Data(#"{"reported_liters":\#(total)}"#.utf8), 200)
        }
        try await client.reportShower(size, in: interval)
    }
    let wrong = Client(token: { "" }) { _ in (Data(#"{"reported_liters":65}"#.utf8), 200) }
    await #expect(throws: ClientError.invalidReply) { try await wrong.reportShower(.standard, in: interval) }
    let changed = Client(token: { "" }) { _ in (Data(), 409) }
    await #expect(throws: ClientError.http(409)) { try await changed.reportShower(.quick, in: interval) }
}

@Test func boundedTrial() async throws {
    func status(_ mode: String, _ trial: String = "null") throws -> Status {
        try Client.decode(Status.self, from: Data("""
        {"now":"\(stamp)","mode":"\(mode)","today":{},"trial":\(trial)}
        """.utf8))
    }
    #expect(try status("dry-run").canCommand)
    #expect(try !status("live").canCommand)
    let waiting = try status("dry-run", #"{"phase":"waiting"}"#)
    #expect(waiting.canStop && waiting.badge == "IN ATTESA")
    let live = try status("live", #"{"phase":"active","end":"1970-01-16T00:00:00Z"}"#)
    #expect(live.canCommand && live.canStop && live.badge == "PROVA LIVE")
    #expect(try !status("live", #"{"phase":"returning"}"#).canCommand)
    #expect(try !status("dry-run", #"{"phase":"finished"}"#).canStop)
    let client = Client(token: { "" }) { request in
        #expect(request.url?.path == "/v1/trial/stop")
        #expect(request.httpMethod == "POST")
        return (Data(#"{"stopping":true}"#.utf8), 200)
    }
    try await client.stopTrial()
    let bad = Client(token: { "" }) { _ in (Data(#"{"stopping":false}"#.utf8), 200) }
    await #expect(throws: ClientError.invalidReply) { try await bad.stopTrial() }
}
