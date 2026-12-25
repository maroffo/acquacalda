// ABOUTME: Presents a rolling 24-hour forecast or a fixed, unsaved shower comparison.
// ABOUTME: A preview never writes the schedule and can be dismissed independently of its editor.

import AcquacaldaCore
import SwiftUI

@Observable @MainActor
final class ForecastModel {
    var data: Forecast?
    var comparison: String?
    var error: String?
    var version = 0
    var loading = false
    var table = false
    var proposed = false
    var hover: Date?

    func showCurrent() {
        comparison = nil
        data = nil
        error = nil
        hover = nil
        proposed = false
        version += 1
    }

    func compare(_ preview: Forecast, title: String) {
        showCurrent()
        comparison = title
        data = preview
        proposed = true
        loading = false
    }

    func run(client: Client) async {
        guard comparison == nil else { return }
        let request = version
        while !Task.isCancelled {
            loading = true
            do {
                let latest = try await client.forecast()
                guard !Task.isCancelled, request == version else { return }
                data = latest
                error = nil
            } catch {
                guard !Task.isCancelled, request == version else { return }
                data = nil
                self.error = (error as? ClientError)?.isAuthenticationFailure == true
                    ? "Accesso negato. Verifica il token API." : "Servizio non raggiungibile. Riprova tra poco."
            }
            loading = false
            try? await Task.sleep(for: .seconds(300))
        }
    }
}

struct ForecastButton: View {
    let monitor: Monitor
    var preview: Forecast?
    var title = ""
    var ends: Date?
    @Environment(\.openWindow) private var openWindow
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        Button {
            if let preview {
                let clipped = (ends ?? preview.to) > preview.to
                monitor.forecast.compare(preview, title: title + (clipped ? " · oltre le 24 ore" : ""))
            } else {
                monitor.forecast.showCurrent()
            }
            dismiss()
            openWindow(id: "forecast")
            NSApp.activate()
        } label: {
            Label(preview == nil ? "Previsioni · 24 ore" : "Confronta le prossime 24 ore",
                  systemImage: "chart.xyaxis.line").frame(maxWidth: .infinity)
        }
    }
}

struct ForecastWindow: View {
    let monitor: Monitor
    @Bindable var model: ForecastModel

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 14) {
                Text("Prossime 24 ore").font(.title2.bold())
                Text(monitor.status?.badge ?? "OFFLINE").font(.caption.bold()).foregroundStyle(.secondary)
                Spacer()
                if model.loading { ProgressView().controlSize(.small) }
                if let data = model.data {
                    Text(stamp(data.from) + " – " + stamp(data.to)).foregroundStyle(.secondary)
                }
                Picker("Vista", selection: $model.table) {
                    Label("Grafici", systemImage: "chart.xyaxis.line").tag(false)
                    Label("Tabella", systemImage: "tablecells").tag(true)
                }
                .labelsHidden().pickerStyle(.segmented).frame(width: 144)
                if model.comparison == nil {
                    Button("Aggiorna", systemImage: "arrow.clockwise") { model.showCurrent() }
                        .labelStyle(.iconOnly).disabled(model.loading)
                }
            }
            .padding(.horizontal, 22).padding(.vertical, 14)
            Divider()
            if let data = model.data, let current = data.current, data.issue == nil {
                if let title = model.comparison {
                    HStack {
                        Label("Anteprima non salvata · " + title, systemImage: "pencil")
                        Spacer()
                        Button("Torna al programma") { model.showCurrent() }
                    }
                    .padding(.horizontal, 22).padding(.vertical, 8)
                    .background(.secondary.opacity(0.08))
                }
                let selected = model.proposed ? data.proposed ?? current : current
                summary(data, current)
                Divider()
                if model.table {
                    ForecastTable(run: selected)
                } else {
                    ScrollView {
                        ForecastCharts(data: data, current: current, selected: selected, model: model)
                            .padding(.horizontal, 24).padding(.vertical, 16)
                    }
                }
            } else {
                ContentUnavailableView(message, systemImage: "chart.xyaxis.line")
            }
        }
        .frame(minWidth: 850, minHeight: 560)
        .environment(\.locale, Locale(identifier: "it_IT"))
        .task(id: refresh) { await model.run(client: monitor.client) }
    }

    private struct Refresh: Equatable {
        let version, calendar: Int
        let uncertain, stale, offline: Bool
    }

    private var refresh: Refresh {
        Refresh(version: model.version, calendar: monitor.calendar.updates,
                uncertain: monitor.decision?.isUncertain == true, stale: monitor.decision?.stale == true,
                offline: monitor.offline)
    }

    private var message: String {
        if let error = model.error { return error }
        if model.loading { return "Calcolo della previsione…" }
        return model.data?.issue == "uncertain" ? "Riserva incerta. Attendi una stima attendibile."
            : "Stima non aggiornata. In attesa di nuove letture."
    }

    private func summary(_ data: Forecast, _ current: Scenario) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 24) {
                total("Programma", current)
                if let proposed = data.proposed, let change = data.costChange {
                    total("Anteprima", proposed)
                    VStack(alignment: .leading, spacing: 3) {
                        Text("Differenza").foregroundStyle(.secondary)
                        Text((change >= 0.005 ? "+" : "") + value(abs(change) < 0.005 ? 0 : change, digits: 2) + " €")
                            .font(.title2.weight(.medium))
                    }
                    Spacer()
                    Picker(model.table ? "Valori" : "Riserva", selection: $model.proposed) {
                        Text("Programma").tag(false)
                        Text("Anteprima").tag(true)
                    }
                    .pickerStyle(.segmented).frame(width: 260)
                } else {
                    Spacer()
                    if let first = current.heating.first {
                        VStack(alignment: .trailing, spacing: 3) {
                            Text(first.start == data.from ? "Riscaldamento da ora" : "Prima accensione")
                                .foregroundStyle(.secondary)
                            Text(extraInterval(first.start, first.end)).font(.title3.weight(.medium))
                        }
                    } else {
                        Text("Nessuna accensione prevista")
                    }
                }
            }
            .monospacedDigit()
            Text("Stima senza nuovi prelievi, con temperatura d’ingresso costante. Le docce richieste indicano la riserva da mantenere.")
                .font(.callout).foregroundStyle(.secondary)
        }
        .padding(.horizontal, 24).padding(.vertical, 12)
    }

    private func total(_ label: String, _ run: Scenario) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(label + " · " + value(run.kwh, digits: 2) + " kWh").foregroundStyle(.secondary)
            Text(value(run.eur, digits: 2) + " €").font(.title2.weight(.medium))
        }
    }
}

private struct ForecastTable: View {
    let run: Scenario

    var body: some View {
        Table(run.points) {
            TableColumn("Data e ora") { Text(stamp($0.at)) }.width(104)
            TableColumn("Stima °C") { Text(value($0.tankC)) }.width(62)
            TableColumn("Pronte") { Text(readyCount($0.showers)) }.width(50)
            TableColumn("Richieste") { Text(String($0.need)) }.width(66)
            TableColumn("Riserva") { Text($0.needReason).help($0.needReason) }.width(min: 95, ideal: 136)
            TableColumn("Scalda") { Text($0.on ? "Sì" : "No") }.width(50)
            TableColumn("Motivo") { Text($0.reason).help($0.reason) }.width(min: 95, ideal: 136)
            TableColumn("Totale €") { Text(value($0.eur, digits: 2)) }.width(62)
        }
    }
}

func readyCount(_ showers: Double?) -> String {
    guard let showers else { return "∞" }
    return value(floor(showers * 10) / 10)
}
