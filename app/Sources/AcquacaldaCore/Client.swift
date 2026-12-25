// ABOUTME: HTTP client for the loopback dry-run service.
// ABOUTME: Decodes RFC 3339 dates and checks acknowledgements before updating the UI.

import Foundation
import Darwin

public enum ClientError: Error, Equatable {
    case http(Int)
    case invalidReply
    case calendarLimit
    case credential

    public var isAuthenticationFailure: Bool {
        self == .credential || self == .http(401)
    }
}

// Calendar data must never follow a redirect away from the local service.
private final class LocalSession: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest) async -> URLRequest? { nil }
}

public struct Client: Sendable {
    typealias Transport = @Sendable (URLRequest) async throws -> (Data, Int)
    private let send: Transport
    private let token: @Sendable () throws -> String

    init(token: @escaping @Sendable () throws -> String, send: @escaping Transport) {
        self.token = token
        self.send = send
    }

    public init() {
        let directory = URL.applicationSupportDirectory.appending(path: "acquacalda/api-auth", directoryHint: .isDirectory)
        token = { try APIToken.read(directory: directory) }
        let configuration = URLSessionConfiguration.ephemeral
        configuration.urlCredentialStorage = nil
        configuration.urlCache = nil
        configuration.connectionProxyDictionary = [:]
        let session = URLSession(configuration: configuration, delegate: LocalSession(), delegateQueue: nil)
        send = { request in
            let (data, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse else { throw ClientError.invalidReply }
            return (data, http.statusCode)
        }
    }

    static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        decoder.dateDecodingStrategy = .custom { decoder in
            let value = try decoder.singleValueContainer().decode(String.self)
            return try Date.ISO8601FormatStyle(includingFractionalSeconds: value.contains(".")).parse(value)
        }
        return try decoder.decode(type, from: data)
    }

    private func request<T: Decodable>(_ path: String, method: String = "GET",
                                       query: [URLQueryItem] = [], body: Data? = nil) async throws -> T {
        var url = URLComponents()
        url.scheme = "http"
        url.host = [24, 16, 8, 0].map { String((INADDR_LOOPBACK >> $0) & 255) }.joined(separator: ".")
        url.port = 8765
        url.path = "/v1/" + path
        if !query.isEmpty { url.queryItems = query }
        guard let endpoint = url.url else { throw ClientError.invalidReply }
        var request = URLRequest(url: endpoint, timeoutInterval: query.isEmpty ? 10 : 120)
        request.setValue("Bearer " + (try token()), forHTTPHeaderField: "Authorization")
        request.httpMethod = method
        request.httpBody = body
        if body != nil { request.setValue("application/json", forHTTPHeaderField: "Content-Type") }
        let (data, status) = try await send(request)
        guard status == 200 else { throw ClientError.http(status) }
        return try Self.decode(T.self, from: data)
    }

    public func forecast() async throws -> Forecast { try await request("forecast") }

    private func comparison(_ preview: Bool) -> [URLQueryItem] {
        preview ? [URLQueryItem(name: "forecast", value: "24h")] : []
    }

    public func status() async throws -> Status { try await request("status") }

    private func period(_ from: Date, _ to: Date) -> [URLQueryItem] {
        [URLQueryItem(name: "from", value: from.ISO8601Format()),
         URLQueryItem(name: "to", value: to.ISO8601Format())]
    }

    public func series(from: Date, to: Date, step: String) async throws -> Series {
        try await request("series", query: period(from, to) + [URLQueryItem(name: "step", value: step)])
    }

    public func daily(from: Date, to: Date) async throws -> Daily {
        try await request("daily", query: period(from, to))
    }

    public func setAtHome(_ on: Bool) async throws {
        try await setAtHome(HomeSetting(on: on))
    }

    public func setAtHome(_ setting: HomeSetting) async throws {
        let reply: HomeSetting = try await request("settings/at-home", method: "PUT",
                                                   body: JSONEncoder().encode(setting))
        guard reply == setting else { throw ClientError.invalidReply }
    }

    public func extraShowers(count: Int, at: Date?, preview: Bool) async throws -> ExtraPlan {
        struct Request: Encodable { let count: Int; let at: String? }
        guard (1...2).contains(count) else { throw ClientError.invalidReply }
        let body = try JSONEncoder().encode(Request(count: count, at: at?.ISO8601Format()))
        let plan: ExtraPlan = try await request(preview ? "extra-showers/preview" : "extra-showers",
                                                method: preview ? "POST" : "PUT", query: comparison(preview),
                                                body: body)
        guard plan.count == count, plan.target >= count, plan.end.timeIntervalSince(plan.start) == 7200,
              at == nil || plan.start.ISO8601Format() == at?.ISO8601Format(),
              preview || plan.canReserve else { throw ClientError.invalidReply }
        return plan
    }

    public func cancelExtra() async throws {
        struct Receipt: Decodable { let count: Int }
        let receipt: Receipt = try await request("extra-showers", method: "PUT",
                                                  body: Data(#"{"count":0}"#.utf8))
        guard receipt.count == 0 else { throw ClientError.invalidReply }
    }

    public func stopTrial() async throws {
        struct Receipt: Decodable { let stopping: Bool }
        let receipt: Receipt = try await request("trial/stop", method: "POST")
        guard receipt.stopping else { throw ClientError.invalidReply }
    }

    public func heatNow() async throws -> Date {
        struct Override: Decodable { let end: Date }
        let reply: Override = try await request("heat-now", method: "POST")
        return reply.end
    }

    public func push(_ update: CalendarUpdate) async throws -> Int {
        struct Receipt: Decodable { let events: Int }
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        let body = try encoder.encode(update)
        guard body.count <= 1 << 20 else { throw ClientError.calendarLimit }
        let reply: Receipt = try await request("calendar", method: "PUT", body: body)
        guard reply.events == update.events.count else { throw ClientError.invalidReply }
        return reply.events
    }
}

extension Client {
    public func history(from: Date, to: Date, step: String) async throws -> (Series, Daily) {
        async let measurements = series(from: from, to: to, step: step)
        // The two evaluations share one slot in the service, so issue them serially.
        let costs = try await daily(from: from, to: to)
        var samples = try await measurements
        if to.timeIntervalSince(from) > 7 * 86400,
           samples.points.prefix(while: { $0.shadowTankC == nil }).contains(where: { $0.powerW != nil }) {
            let older: HistoryReport = try await request("report", query: period(from, to))
            samples.fillPrefix(older)
        }
        return (samples, costs)
    }
}

extension Client {
    public func reportShower(_ size: ShowerSize, in interval: ReportInterval) async throws {
        struct Report: Encodable {
            let meterCutoff: String
            let previousLiters, liters: Int
        }
        struct Receipt: Decodable { let reportedLiters: Int }
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        let report = Report(meterCutoff: interval.meterCutoff.ISO8601Format(),
                            previousLiters: interval.previousLiters, liters: size.rawValue)
        let receipt: Receipt = try await request("completed-showers", method: "PUT", body: encoder.encode(report))
        guard receipt.reportedLiters == interval.previousLiters + size.rawValue else { throw ClientError.invalidReply }
    }

    public func showers() async throws -> ShowerAgenda { try await request("showers") }

    public func changeShower(_ window: ShowerWindow, to: Date?, preview: Bool) async throws -> ChangePlan {
        struct Edit: Encodable {
            let action, start, end: String
            let remaining: Int
            let to: String?
        }
        guard window.remaining > 0, (to ?? window.end) >= window.end else { throw ClientError.invalidReply }
        let edit = Edit(action: to == nil ? "cancel" : "postpone", start: window.start.ISO8601Format(),
                        end: window.end.ISO8601Format(), remaining: window.remaining, to: to?.ISO8601Format())
        let plan: ChangePlan = try await request(preview ? "shower-changes/preview" : "shower-changes",
                                                 method: preview ? "POST" : "PUT", query: comparison(preview),
                                                 body: JSONEncoder().encode(edit))
        guard plan.start == window.start, plan.end == window.end, plan.to?.ISO8601Format() == edit.to,
              plan.before > 0, plan.after == plan.before - 1,
              preview ? plan.id == 0 : (plan.id > 0 && plan.canConfirm) else { throw ClientError.invalidReply }
        return plan
    }

    public func restoreShower(_ id: Int) async throws {
        struct Restore: Encodable { let action = "restore"; let id: Int }
        struct Receipt: Decodable { let restored: Int }
        guard id > 0 else { throw ClientError.invalidReply }
        let reply: Receipt = try await request("shower-changes", method: "PUT",
                                               body: JSONEncoder().encode(Restore(id: id)))
        guard reply.restored == id else { throw ClientError.invalidReply }
    }
}
