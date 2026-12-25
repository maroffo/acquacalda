// ABOUTME: Menu bar application with history and forecast windows.
// ABOUTME: The label shows estimated temperature and distinguishes stale or insufficient supply.

import AcquacaldaCore
import SwiftUI

@main
struct AcquacaldaApp: App {
    private let monitor = Monitor()

    var body: some Scene {
        MenuBarExtra {
            Controls(monitor: monitor)
        } label: {
            HStack(spacing: 3) {
                Image(systemName: "shower")
                Text(monitor.decision?.tankC.map { "\(Int($0.rounded()))°" } ?? "··°")
                if monitor.authenticationFailed { Image(systemName: "lock.fill") }
                else if monitor.offline { Image(systemName: "wifi.slash") }
                else if monitor.decision?.indicator == .stale { Image(systemName: "clock.badge.exclamationmark") }
                else if monitor.decision?.indicator == .uncertain { Image(systemName: "questionmark.circle.fill") }
                else if monitor.decision?.indicator == .shortage { Image(systemName: "exclamationmark.triangle.fill") }
            }
            .monospacedDigit()
        }
        .menuBarExtraStyle(.window)

        Window("Previsioni di Acquacalda", id: "forecast") {
            ForecastWindow(monitor: monitor, model: monitor.forecast)
        }
        .defaultLaunchBehavior(.suppressed)
        .restorationBehavior(.disabled)
        .defaultSize(width: 1000, height: 820)

        Window("Acquacalda", id: "history") {
            HistoryWindow(monitor: monitor, model: monitor.history)
        }
        .defaultLaunchBehavior(.suppressed)
        .restorationBehavior(.disabled)
        .defaultSize(width: 1040, height: 820)
    }
}

private struct Controls: View {
    let monitor: Monitor
    @Environment(\.openWindow) private var openWindow
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("Acquacalda").font(.headline)
                Spacer()
                Text(monitor.status?.badge ?? "OFFLINE").font(.caption.bold()).tracking(1)
                    .padding(.horizontal, 8).padding(.vertical, 4)
                    .background(.secondary.opacity(0.13), in: Capsule())
            }
            if monitor.confirmingStop {
                Text("Terminare la prova?").font(.headline)
                Text("Se la presa è stata spenta da Acquacalda, verrà riaccesa per lasciare il controllo al termostato. La prova non ripartirà.")
                    .fixedSize(horizontal: false, vertical: true)
                HStack {
                    Button("Indietro") { monitor.confirmingStop = false }
                    Spacer()
                    Button("Termina prova", action: monitor.stopTrial)
                }
            } else if let interval = monitor.showerReport {
                ShowerReportEditor(monitor: monitor, interval: interval)
            } else if let day = monitor.homeEditor {
                HomeEditor(monitor: monitor, day: day)
            } else if let editor = monitor.extraEditor {
                ExtraEditor(monitor: monitor, model: editor) { monitor.extraEditor = nil }
            } else if let manager = monitor.showerManager {
                ShowerManager(monitor: monitor, model: manager)
            } else {
                if monitor.status?.canStop == true {
                    HStack {
                        if let end = monitor.status?.trial?.end {
                            Text("Fino al \(end, format: .dateTime.day().month(.abbreviated).hour().minute())")
                        } else {
                            Text("Prova di 15 giorni")
                        }
                        Spacer()
                        Button("Termina…") { monitor.confirmingStop = true }
                            .disabled(monitor.busy)
                    }
                }
                summary
                Divider()
                Group {
                    if let home = monitor.status?.atHome {
                        HStack {
                            Toggle("A casa", isOn: Binding(get: { home.on }, set: { monitor.changeHome($0) }))
                            Spacer()
                            Button {
                                monitor.editHome()
                            } label: {
                                if let last = home.lastDay() {
                                    Text("Fino al \(last, format: .dateTime.day().month(.abbreviated).year())")
                                } else {
                                    Label("Fino al…", systemImage: "calendar")
                                }
                            }
                            .help("Scegli l’ultimo giorno di A casa")
                        }
                    } else if monitor.status != nil {
                        Text("Aggiorna il servizio per usare A casa.").font(.callout)
                    }
                    if let x = monitor.status?.extra {
                        HStack {
                            Text(x.count == 1 ? "+1 doccia extra" : "+\(x.count) docce extra").bold()
                            Spacer()
                            Button("Annulla extra", action: monitor.cancelExtra)
                        }
                        Text(extraInterval(x.start, x.end)).font(.callout)
                    }
                    Button(action: monitor.beginReport) {
                        Label("Ho fatto una doccia…", systemImage: "drop")
                            .frame(maxWidth: .infinity)
                    }
                    .controlSize(.large)
                    .disabled(monitor.decision?.reportInterval == nil)
                    Button {
                        monitor.showerManager = ShowerManagerModel()
                    } label: {
                        Label("Gestisci docce…", systemImage: "shower")
                            .frame(maxWidth: .infinity)
                    }
                    .controlSize(.large)
                    ForecastButton(monitor: monitor)
                        .controlSize(.large)
                    Button(action: monitor.heat) {
                        Label("Scalda adesso · 2 ore", systemImage: "flame")
                            .frame(maxWidth: .infinity)
                    }
                    .controlSize(.large)
                }
                .disabled(monitor.busy || !monitor.canCommand)
                Text(monitor.controlNote)
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                if let feedback = monitor.feedback { Text(feedback).font(.callout) }
                Divider()
                Toggle("Apri all’accesso", isOn: Binding(get: { monitor.login }, set: monitor.setLogin))
                if let note = monitor.loginNote { Text(note).font(.callout) }
                HStack {
                    Button("Apri grafici") {
                        dismiss()
                        openWindow(id: "history")
                        NSApp.activate()
                    }
                    .buttonStyle(.borderedProminent)
                    Spacer()
                    Button("Esci") { NSApp.terminate(nil) }.keyboardShortcut("q")
                }
            }
        }
        .environment(\.locale, Locale(identifier: "it_IT"))
        .toggleStyle(.switch)
        .padding(18)
        .frame(width: 320)
    }

    private func uncertaintyMessage(_ reason: String?) -> String {
        switch reason {
        case "heating": "Ciclo in corso. La stima verrà aggiornata allo stacco del termostato."
        case "off": "Presa spenta. I prelievi possono passare inosservati."
        default: "Letture incomplete. In attesa del prossimo stacco del termostato."
        }
    }

    @ViewBuilder private var summary: some View {
        if let status = monitor.status {
            if let d = monitor.decision {
                Text(status.mode == "live" ? "Temperatura stimata · senza sonda" : "Stima corrente · serbatoio simulato").foregroundStyle(.secondary)
                HStack(alignment: .firstTextBaseline) {
                    Text(d.tankC.map { "\(Int($0.rounded())) °C" } ?? "n.d.")
                        .font(.system(size: 30, weight: .medium, design: .rounded))
                    Spacer()
                    if status.mode == "live", let plug = status.plug {
                        Text(plug.on ? "Presa accesa" : "Presa spenta").font(.headline)
                    } else {
                        Text(d.on ? "Riscaldamento" : "In pausa").font(.headline)
                    }
                }
                if let liters = d.reportedLiters, liters > 0 {
                    Label("\(liters) L segnalati · stima provvisoria", systemImage: "drop")
                        .font(.callout)
                }
                if d.stale {
                    Label("Decisione non aggiornata", systemImage: "clock")
                } else if d.isUncertain {
                    Label("Riserva incerta", systemImage: "questionmark.circle")
                    Text(uncertaintyMessage(d.uncertainty))
                        .font(.callout).fixedSize(horizontal: false, vertical: true)
                    Text("Docce richieste \(d.need) · \(d.needReason)")
                } else {
                    Text("Motivo · \(d.reason)")
                    let ready = d.showers.map { $0.formatted(.number.precision(.fractionLength(1)).rounded(rule: .down)) } ?? "∞"
                    Text("Docce pronte \(ready) su \(d.need) · \(d.needReason)")
                    if d.isShort { Label("Docce insufficienti", systemImage: "exclamationmark.triangle") }
                }
            } else {
                Text(status.evaluation?.message ?? "Stima in preparazione")
            }
            if let watts = status.plug?.powerW, let cost = status.today.eur {
                Text("Presa \(Int(watts.rounded())) W · Oggi \(cost, format: .currency(code: "EUR"))")
                    .foregroundStyle(.secondary)
            }
        } else if monitor.authenticationFailed {
            Label("Accesso al servizio non riuscito", systemImage: "lock.fill")
            Text("Verifica che il servizio sia aggiornato e che il token API sia leggibile.")
                .font(.callout).fixedSize(horizontal: false, vertical: true)
        } else {
            Text(monitor.offline ? "Servizio non raggiungibile" : "Connessione in corso…")
        }
    }
}

private struct HomeEditor: View {
    let monitor: Monitor
    let day: Date

    var body: some View {
        let start = Calendar.current.startOfDay(for: Date())
        let unavailable = monitor.busy || !monitor.canCommand || monitor.status?.atHome == nil
        Text("A casa fino al…").font(.title2.bold())
        Text("Scegli l’ultimo giorno incluso. La fascia di risparmio diurna riprenderà dal giorno successivo.")
            .font(.callout).fixedSize(horizontal: false, vertical: true)
        DatePicker("Ultimo giorno incluso", selection: Binding(get: { day }, set: { monitor.homeEditor = $0 }),
                   in: start..., displayedComponents: .date)
            .datePickerStyle(.graphical)
            .labelsHidden()
            .frame(maxWidth: .infinity)
            .disabled(unavailable)
        if let feedback = monitor.feedback { Text(feedback).font(.callout) }
        if monitor.status?.atHome?.through != nil {
            Button("Mantieni A casa senza scadenza") { monitor.changeHome(true) }
                .disabled(unavailable)
        }
        HStack {
            Button("Indietro") { monitor.homeEditor = nil }.disabled(monitor.busy)
            Spacer()
            Button("Conferma") { monitor.changeHome(true, through: day) }
                .buttonStyle(.borderedProminent)
                .disabled(unavailable || day < start)
        }
    }
}

private struct ShowerReportEditor: View {
    let monitor: Monitor
    let interval: ReportInterval

    private func title(_ size: ShowerSize) -> String {
        switch size {
        case .quick: "Veloce"
        case .standard: "Normale"
        case .long: "Lunga"
        }
    }

    var body: some View {
        let changed = monitor.decision?.reportInterval != interval
        Text("Ho fatto una doccia").font(.title2.bold())
        Text("Ultimo stacco · \(interval.meterCutoff, format: .dateTime.day().month(.abbreviated).hour().minute())")
        if interval.previousLiters > 0 {
            Text("Già segnalati da allora · \(interval.previousLiters) L").bold()
        }
        Text("Scegli il consumo di una doccia fatta dopo l’ultimo stacco. La stima si correggerà al prossimo stacco.")
            .font(.callout).fixedSize(horizontal: false, vertical: true)
        ForEach(ShowerSize.allCases, id: \.rawValue) { size in
            Button {
                monitor.reportShower(size, in: interval)
            } label: {
                HStack {
                    Text(title(size))
                    Spacer()
                    Text("\(size.rawValue) L").monospacedDigit()
                }
                .padding(.horizontal, 6)
            }
            .controlSize(.large)
            .disabled(monitor.busy || changed || !monitor.canCommand)
        }
        if changed {
            Text("Stima cambiata o non disponibile. Torna indietro e controlla i dati.")
                .font(.callout).fixedSize(horizontal: false, vertical: true)
        } else if let feedback = monitor.feedback {
            Text(feedback).font(.callout)
        }
        Text("Il recupero segue la riserva prevista. " + monitor.controlNote)
            .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        Button("Indietro") { monitor.showerReport = nil }.disabled(monitor.busy)
    }
}
