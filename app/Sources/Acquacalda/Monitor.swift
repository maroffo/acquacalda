// ABOUTME: Main actor state shared by the status item, popover and chart window.
// ABOUTME: Serializes user commands and refreshes the confirmed schedule after each change.

import AcquacaldaCore
import Foundation
import Observation
import ServiceManagement

@MainActor @Observable
final class Monitor {
    var showerManager: ShowerManagerModel?
    var extraEditor: ExtraEditorModel?
    let client = Client()
    let history = HistoryModel()
    let forecast = ForecastModel()
    let calendar: CalendarBridge
    private let notifications = Notifications()
    private(set) var status: Status?
    private(set) var offline = false
    private(set) var authenticationFailed = false
    private(set) var busy = false
    var showerReport: ReportInterval?
    var homeEditor: Date?
    private(set) var login = false
    private(set) var loginNote: String?
    private(set) var feedback: String?
    var decision: Decision? { status?.evaluation?.decision }

    init() {
        calendar = CalendarBridge(client: client, history: history)
        Task {
            await calendar.start()
            await notifications.authorize()
        }
        let defaults = UserDefaults.standard
        if !defaults.bool(forKey: "loginConfigured") && SMAppService.mainApp.status == .notRegistered {
            setLogin(true)
        } else {
            readLogin()
        }
        Task {
            while !Task.isCancelled {
                await refresh()
                try? await Task.sleep(for: .seconds(30))
            }
        }
    }

    private func readLogin() {
        let state = SMAppService.mainApp.status
        login = state == .enabled || state == .requiresApproval
        loginNote = state == .requiresApproval ? "Autorizza l’app in Elementi login." : nil
    }

    func setLogin(_ enabled: Bool) {
        do {
            if enabled { try SMAppService.mainApp.register() }
            else { try SMAppService.mainApp.unregister() }
            UserDefaults.standard.set(true, forKey: "loginConfigured")
            readLogin()
        } catch {
            readLogin()
            loginNote = "Verifica Elementi login nelle impostazioni."
        }
    }

    private var revision = 0

    private func refresh() async {
        revision += 1
        let request = revision
        let latest: Status?
        var denied = false
        do {
            latest = try await client.status()
        } catch {
            latest = nil
            denied = (error as? ClientError)?.isAuthenticationFailure == true
        }
        guard request == revision else { return }
        authenticationFailed = denied
        status = latest
        offline = latest == nil
        await notifications.observe(online: !offline, decision: decision)
    }

    func beginReport() {
        feedback = nil
        showerReport = decision?.reportInterval
    }

    func reportShower(_ size: ShowerSize, in interval: ReportInterval) {
        guard interval == showerReport, interval == decision?.reportInterval else { return }
        command {
            try await self.client.reportShower(size, in: interval)
            self.showerReport = nil
            return "Doccia da \(size.rawValue) L segnalata."
        }
    }

    func editHome() {
        feedback = nil
        homeEditor = status?.atHome?.lastDay() ?? Date()
    }

    func changeHome(_ enabled: Bool, through day: Date? = nil) {
        command {
            try await self.client.setAtHome(HomeSetting(on: enabled, through: day))
            self.homeEditor = nil
            self.history.reload += 1
            if !enabled { return "Programma ordinario ripristinato." }
            return day == nil ? "A casa senza scadenza." : "Scadenza salvata."
        }
    }

    func applyChange(_ window: ShowerWindow, to date: Date?) {
        command {
            let plan = try await self.client.changeShower(window, to: date, preview: false)
            self.history.reload += 1
            if date == nil { return "Una doccia annullata." }
            return plan.issue == "uncertain" ? "Doccia posticipata. Riserva incerta." : "Doccia posticipata."
        }
    }

    func restoreChange(_ id: Int) {
        command {
            try await self.client.restoreShower(id)
            self.history.reload += 1
            return "Programma ripristinato per una doccia."
        }
    }

    func reserveExtra(_ count: Int, at: Date?) {
        command {
            let plan = try await self.client.extraShowers(count: count, at: at, preview: false)
            return plan.issue == "uncertain" ? "Richiesta salvata. Riserva da confermare." : "Richiesta salvata."
        }
    }

    func cancelExtra() {
        command {
            try await self.client.cancelExtra()
            return "Richiesta extra annullata."
        }
    }

    func heat() {
        command {
            let end = try await self.client.heatNow()
            return "Simulazione attiva fino alle " + end.formatted(date: .omitted, time: .shortened)
        }
    }

    private func command(_ action: @escaping @MainActor () async throws -> String) {
        guard !busy, status?.mode == "dry-run" else { return }
        busy = true
        feedback = nil
        Task {
            do {
                feedback = try await action()
                forecast.showCurrent()
                try await Task.sleep(for: .seconds(1))
            } catch ClientError.http(409) {
                if showerReport != nil {
                    showerReport = nil
                    feedback = "Stacco o totale cambiato. Controlla le docce già segnalate."
                } else {
                    feedback = "Il programma è cambiato. Riapri Gestisci docce."
                }
            } catch ClientError.http(422) {
                feedback = "Stima cambiata. Verifica di nuovo la riserva."
            } catch {
                feedback = "Comando non confermato. Verifica il servizio."
            }
            await refresh()
            busy = false
        }
    }
}
