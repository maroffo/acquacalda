// ABOUTME: Exercises read-only projections, missing estimates and comparison snapshots.
// ABOUTME: Uses irregular synthetic samples to test hover lookup and heating windows.

import Foundation
import Testing
@testable import AcquacaldaCore

private let epoch = Date(timeIntervalSince1970: 0)
private let range = #""from":"1970-01-01T00:00:00Z","to":"1970-01-02T00:00:00Z""#

private func scenario(_ price: Double) -> String {
    let points = [0, 170, 470, 770, 86400].map { offset in
        let date = epoch.addingTimeInterval(Double(offset)).ISO8601Format()
        return """
        {"at":"\(date)","tank_c":50,"need":1,"need_reason":"base","showers":null,
         "reason":"base","on":\(offset < 470 || offset == 770),"eur":\(offset == 86400 ? price : 0)}
        """
    }
    return """
    {"kwh":2,"eur":\(price),"points":[\(points.joined(separator: ","))]}
    """
}

@Test func forecastTimeline() async throws {
    let client = Client(token: { String(repeating: "a", count: 64) }) { request in
        #expect(request.url?.path == "/v1/forecast" && request.httpMethod == "GET")
        #expect(request.value(forHTTPHeaderField: "Authorization") != nil)
        #expect(request.httpBody == nil)
        return (Data("{\(range),\"current\":\(scenario(0.5))}".utf8), 200)
    }
    let data = try await client.forecast()
    let run = try #require(data.current)
    #expect(run.points[0].showers == nil)
    #expect(run.sample(at: epoch.addingTimeInterval(469))?.at == epoch.addingTimeInterval(170))
    #expect(run.sample(at: epoch.addingTimeInterval(470))?.on == false)
    #expect(run.heating.count == 2)
    #expect(run.heating.first?.duration == 470)
    #expect(run.heating.last?.end == data.to)
    #expect(data.proposed == nil)
}

@Test func forecastComparison() throws {
    let data = try Client.decode(ChangePlan.self, from: Data("""
    {"id":0,"start":"1970-01-01T00:00:00Z","end":"1970-01-01T01:00:00Z","before":1,"after":0,
    "target":0,"forecast":{\(range),"current":\(scenario(0.5)),"proposed":\(scenario(0.25))}}
    """.utf8))
    #expect(data.forecast?.costChange == -0.25)
    let uncertain = try Client.decode(Forecast.self, from: Data("{\(range),\"issue\":\"uncertain\"}".utf8))
    #expect(uncertain.issue == "uncertain" && uncertain.current == nil)
    #expect(uncertain.costChange == nil)
}

@Test func forecastRejectsBrokenAxis() throws {
    let reversed = #""from":"1970-01-02T00:00:00Z","to":"1970-01-01T00:00:00Z""#
    let incomplete = scenario(0.5).replacingOccurrences(of: "1970-01-02", with: "1970-01-01")
    for json in ["{\(reversed),\"current\":\(scenario(0.5))}",
                 "{\(range),\"current\":\(incomplete)}",
                 "{\(range),\"current\":\(scenario(0.5)),\"proposed\":\(incomplete)}"] {
        #expect(throws: ClientError.invalidReply) {
            try Client.decode(Forecast.self, from: Data(json.utf8))
        }
    }
}
