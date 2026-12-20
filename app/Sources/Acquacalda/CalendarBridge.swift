// ABOUTME: Reads one authorized calendar and sends a rolling month to the local service.
// ABOUTME: Keeps EventKit objects on one actor and serializes overlapping sync requests.

import AcquacaldaCore
import EventKit
import Observation

private actor CalendarSource {
    private let store = EKEventStore()

    func authorize() async -> Bool {
        if EKEventStore.authorizationStatus(for: .event) == .notDetermined {
            return (try? await store.requestFullAccessToEvents()) == true
        }
        return EKEventStore.authorizationStatus(for: .event) == .fullAccess
    }

    func choices() -> [CalendarChoice] {
        store.calendars(for: .event).map { CalendarChoice(id: $0.calendarIdentifier, name: $0.title) }
    }

    func events(id: String, from: Date, to: Date) -> [CalendarEvent]? {
        guard EKEventStore.authorizationStatus(for: .event) == .fullAccess,
              let calendar = store.calendar(withIdentifier: id) else { return nil }
        let filter = store.predicateForEvents(withStart: from, end: to, calendars: [calendar])
        let events = store.events(matching: filter)
        guard EKEventStore.authorizationStatus(for: .event) == .fullAccess else { return nil }
        return events.filter { $0.status != .canceled }.compactMap(CalendarEvent.init)
    }
}

@MainActor @Observable
final class CalendarBridge {
    private let source = CalendarSource()
    private let client: Client
    private let history: HistoryModel
    private(set) var choices: [CalendarChoice] = []
    private(set) var selected = ""
    private(set) var message = "Accesso al calendario…"
    private(set) var denied = false
    private(set) var updates = 0
    private var running = false
    private var pending = false

    init(client: Client, history: HistoryModel) {
        self.client = client
        self.history = history
    }

    func start() async {
        _ = await source.authorize()
        sync()
        Task {
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(3600))
                sync()
            }
        }
        Task {
            for await _ in NotificationCenter.default.notifications(named: .EKEventStoreChanged).map({ _ in () }) {
                sync()
            }
        }
    }

    func choose(_ id: String) {
        guard choices.contains(where: { $0.id == id }) else { return }
        UserDefaults.standard.set(id, forKey: "calendarID")
        selected = id
        history.events = []
        sync()
    }

    func sync() {
        pending = true
        guard !running else { return }
        running = true
        Task {
            while pending {
                pending = false
                await update()
            }
            running = false
        }
    }

    func refreshHistory() async {
        let id = selected
        guard !id.isEmpty else { return }
        let now = Date()
        let events = await source.events(id: id, from: now.addingTimeInterval(-30 * 86400), to: now)
        if selected == id { history.events = events ?? [] }
    }

    private func update() async {
        denied = EKEventStore.authorizationStatus(for: .event) != .fullAccess
        if denied {
            choices = []
            selected = ""
            history.events = []
            message = "Consenti l’accesso completo in Privacy e sicurezza."
            return
        }
        choices = await source.choices()
        let defaults = UserDefaults.standard
        guard let id = CalendarChoice.resolve(defaults.string(forKey: "calendarID"), among: choices) else {
            selected = ""
            history.events = []
            message = "Scegli un calendario per sincronizzare gli eventi."
            return
        }
        selected = id
        defaults.set(id, forKey: "calendarID")
        message = "Sincronizzazione…"
        await refreshHistory()
        let now = Date()
        guard let events = await source.events(id: id, from: now, to: now.addingTimeInterval(30 * 86400)),
              selected == id else {
            message = "Calendario non disponibile."
            return
        }
        do {
            let count = try await client.push(CalendarUpdate(from: now, events: events))
            updates += 1
            message = "Prossimi 30 giorni · \(count) eventi ricevuti alle " + now.formatted(date: .omitted, time: .shortened)
        } catch let error as ClientError where error.isAuthenticationFailure {
            message = "Accesso negato. Verifica il token API."
        } catch ClientError.calendarLimit {
            message = "Troppi dati per il servizio. Nessun aggiornamento."
        } catch {
            message = "Invio non confermato. Riprova."
        }
    }
}
