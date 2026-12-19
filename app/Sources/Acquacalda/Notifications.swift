// ABOUTME: Presents local system notifications even while the history window is active.
// ABOUTME: Holds new episodes until authorization completes and retries failed submissions.

import AcquacaldaCore
import UserNotifications

private final class Presentation: NSObject, UNUserNotificationCenterDelegate {
    func userNotificationCenter(_ center: UNUserNotificationCenter,
                                willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        [.banner, .list, .sound]
    }
}

@MainActor
final class Notifications {
    private let presentation = Presentation()
    private var episodes = Alerts()
    private var pending: Set<Alert> = []
    private var allowed = false
    private let center = UNUserNotificationCenter.current()

    func authorize() async {
        center.delegate = presentation
        allowed = (try? await center.requestAuthorization(options: [.alert, .sound])) == true
        await deliver()
    }

    func observe(online: Bool, decision: Decision?) async {
        if online { pending.remove(.offline) }
        if let decision, !decision.stale { pending.remove(.stale) }
        if decision?.indicator != .shortage { pending.remove(.shortage) }
        pending.formUnion(episodes.poll(online: online, decision: decision, now: Date()))
        await deliver()
    }

    private func deliver() async {
        guard allowed else { return }
        for alert in pending {
            pending.remove(alert)
            let content = UNMutableNotificationContent()
            content.title = "Acquacalda · Dry run"
            content.sound = .default
            content.body = switch alert {
            case .offline: "Lo stato del servizio non è disponibile da almeno 5 minuti."
            case .stale: "Decisione non aggiornata. Controlla le letture della presa."
            case .shortage: "Da 15 minuti le docce pronte sono meno di quelle richieste."
            }
            do {
                try await center.add(UNNotificationRequest(identifier: alert.notificationID, content: content, trigger: nil))
            } catch {
                pending.insert(alert)
            }
        }
    }
}
