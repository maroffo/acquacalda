// ABOUTME: Exercises authenticated shower edits using synthetic relative times.
// ABOUTME: Checks preview isolation, acknowledgements and local morning selection.

import Foundation
import Testing
@testable import AcquacaldaCore

private let start = Date(timeIntervalSince1970: 0)
private let end = start.addingTimeInterval(3600)
private let source = ShowerWindow(start: start, end: end, remaining: 2, total: 2)
private let interval = #""start":"1970-01-01T00:00:00Z","end":"1970-01-01T01:00:00Z""#
private let token = String(repeating: "b", count: 64)

@Test func showerAgenda() async throws {
    let client = Client(token: { token }) { request in
        #expect(request.url?.path == "/v1/showers")
        #expect(request.httpMethod == "GET")
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer " + token)
        return (Data("""
            {"windows":[{\(interval),"remaining":2,"total":2}],
             "changes":[{"id":7,\(interval)}]}
            """.utf8), 200)
    }
    let agenda = try await client.showers()
    #expect(agenda.windows == [source])
    #expect(agenda.changes.first?.id == 7)
    #expect(agenda.changes.first?.to == nil)
    var calendar = Calendar(identifier: .gregorian)
    calendar.timeZone = .gmt
    let next = start.addingTimeInterval(86400 + 600)
    let w = ShowerWindow(start: next, end: next.addingTimeInterval(60), remaining: 1, total: 1)
    let a = ShowerAgenda(windows: [source, w], changes: [])
    #expect(a.tomorrowMorning(after: source, now: start, calendar: calendar) == next)
    #expect(a.tomorrowMorning(after: w, now: start, calendar: calendar) == nil)
}

@Test func showerEdits() async throws {
    for move in [true, false] {
        for preview in [true, false] {
            let client = Client(token: { token }) { req in
                #expect(req.url?.query == (preview ? "forecast=24h" : nil))
                #expect(req.url?.path == (preview ? "/v1/shower-changes/preview" : "/v1/shower-changes"))
                #expect(req.httpMethod == (preview ? "POST" : "PUT"))
                let body = try #require(JSONSerialization.jsonObject(with: req.httpBody!) as? [String: Any])
                #expect(body["action"] as? String == (move ? "postpone" : "cancel"))
                #expect(body["remaining"] as? Int == 2)
                #expect(body["start"] as? String == start.ISO8601Format())
                #expect(body["end"] as? String == end.ISO8601Format())
                #expect(body["to"] as? String == (move ? end.ISO8601Format() : nil))
                let dest = move ? #","to":"1970-01-01T01:00:00Z","issue":"uncertain""# : ""
                return (Data("""
                    {"id":\(preview ? 0 : 7),\(interval),"before":2,"after":1,"target":\(move ? 3 : 0)\(dest)}
                    """.utf8), 200)
            }
            let plan = try await client.changeShower(source, to: move ? end : nil, preview: preview)
            #expect(plan.canConfirm)
            #expect(plan.after == 1)
        }
    }
}

@Test func showerFailures() async throws {
    let client = Client(token: { token }) { req in
        let body = try #require(JSONSerialization.jsonObject(with: req.httpBody!) as? [String: Any])
        if body["action"] as? String == "restore" {
            #expect(req.httpMethod == "PUT" && req.url?.path == "/v1/shower-changes")
            return (Data(#"{"restored":7}"#.utf8), 200)
        }
        return (Data(), 409)
    }
    try await client.restoreShower(7)
    await #expect(throws: ClientError.invalidReply) { try await client.restoreShower(8) }
    await #expect(throws: ClientError.http(409)) { try await client.changeShower(source, to: nil, preview: false) }
    let empty = ShowerWindow(start: start, end: end, remaining: 0, total: 1)
    await #expect(throws: ClientError.invalidReply) { try await client.changeShower(empty, to: nil, preview: true) }
    let blocked = try Client.decode(ChangePlan.self, from: Data("""
        {"id":0,\(interval),"before":2,"after":1,"target":4,"to":"1970-01-01T01:00:00Z","issue":"capacity"}
        """.utf8))
    #expect(!blocked.canConfirm)
}
