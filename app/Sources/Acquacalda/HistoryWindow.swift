// ABOUTME: The history window owns the refresh task for the visible range.
// ABOUTME: Charts and tables share one snapshot and one calendar selection.

import AcquacaldaCore
import SwiftUI

enum Span: String, CaseIterable {
    case day = "24 ore", week = "7 giorni", month = "30 giorni"

    var days: Int {
        switch self { case .day: 1; case .week: 7; case .month: 30 }
    }
    var step: String {
        switch self { case .day: "5m"; case .week: "15m"; case .month: "1h" }
    }
}

@Observable @MainActor
final class HistoryModel {
    var span = Span.day
    var table = false
    var tableSection = 0
    var snapshot: Snapshot?
    var error: String?
    var loading = false
    var hover: Date?
    var events: [CalendarEvent] = []
    var reload = 0

    func run(client: Client, calendar: CalendarBridge) async {
        let selected = span
        if snapshot?.span != selected { snapshot = nil }
        hover = nil
        while !Task.isCancelled {
            loading = true
            error = nil
            await calendar.refreshHistory()
            let end = Date()
            let start = end.addingTimeInterval(-Double(selected.days) * 86400)
            do {
                let (series, daily) = try await client.history(from: start, to: end, step: selected.step)
                try Task.checkCancellation()
                snapshot = Snapshot(span: selected, series: series, daily: daily)
            } catch {
                if Task.isCancelled { return }
                self.error = (error as? ClientError)?.isAuthenticationFailure == true
                    ? "Accesso negato. Verifica il token API."
                    : "Aggiornamento non riuscito. Riprova tra poco."
            }
            loading = false
            try? await Task.sleep(for: .seconds(300))
        }
    }
}

struct Snapshot {
    let span: Span
    let series: Series
    let daily: Daily
    var domain: ClosedRange<Date> { series.from...series.to }
    var dates: [Date] {
        let count = span == .week ? 7 : 6
        return (0...count).map { series.from.addingTimeInterval(series.to.timeIntervalSince(series.from) * Double($0) / Double(count)) }
    }

    func sample(at date: Date?) -> Sample? {
        guard let date else { return series.points.last }
        let offset = Int(date.timeIntervalSince(series.from) / Double(series.stepSeconds))
        return series.points.indices.contains(offset) ? series.points[offset] : series.points.last
    }
}

struct HistoryWindow: View {
    let monitor: Monitor
    @Bindable var model: HistoryModel

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 14) {
                Picker("Periodo", selection: $model.span) {
                    ForEach(Span.allCases, id: \.self) { Text($0.rawValue) }
                }
                .labelsHidden().pickerStyle(.segmented).frame(width: 270)
                Picker("Vista", selection: $model.table) {
                    Label("Grafici", systemImage: "chart.xyaxis.line").tag(false)
                    Label("Tabella", systemImage: "tablecells").tag(true)
                }
                .labelsHidden().pickerStyle(.segmented).frame(width: 110)
                Spacer()
                if model.loading { ProgressView().controlSize(.small) }
                if let date = model.snapshot?.series.to {
                    Text("Aggiornato alle \(date, format: .dateTime.hour().minute())")
                        .foregroundStyle(.secondary)
                }
                Button("Aggiorna", systemImage: "arrow.clockwise") { model.reload += 1 }
                    .labelStyle(.iconOnly).disabled(model.loading)
            }
            .padding(.horizontal, 22).padding(.vertical, 12)
            HStack {
                let calendar = monitor.calendar
                Picker("Calendario", selection: Binding(get: { calendar.selected }, set: calendar.choose)) {
                    Text("Scegli…").tag("").disabled(true)
                    ForEach(calendar.choices) { Text($0.name).tag($0.id) }
                }
                .frame(width: 260).disabled(calendar.choices.isEmpty)
                Text(calendar.message).foregroundStyle(.secondary).lineLimit(1)
                Spacer()
                Button("Sincronizza", systemImage: "arrow.triangle.2.circlepath") { calendar.sync() }
            }
            .padding(.horizontal, 22).padding(.bottom, 12)
            Divider()
            if let error = model.error { Text(error).padding(8) }
            if let data = model.snapshot {
                if model.table {
                    ValuesTable(data: data, model: model)
                } else {
                    ScrollView {
                        Dashboard(data: data, model: model)
                            .padding(.horizontal, 24).padding(.vertical, 16)
                    }
                }
            } else {
                ContentUnavailableView(model.loading ? "Caricamento dei dati…" : "Dati non disponibili",
                                       systemImage: "chart.xyaxis.line")
            }
        }
        .frame(minWidth: 850, minHeight: 580)
        .environment(\.locale, Locale(identifier: "it_IT"))
        .task(id: "\(model.span.rawValue)-\(model.reload)") {
            await model.run(client: monitor.client, calendar: monitor.calendar)
        }
    }
}

func value(_ number: Double?, digits: Int = 1) -> String {
    number?.formatted(.number.locale(Locale(identifier: "it_IT")).precision(.fractionLength(digits))) ?? "n.d."
}

func stamp(_ date: Date) -> String {
    date.formatted(.dateTime.locale(Locale(identifier: "it_IT")).day().month(.abbreviated).hour().minute())
}

private struct ValuesTable: View {
    let data: Snapshot
    @Bindable var model: HistoryModel

    var body: some View {
        Picker("Valori", selection: $model.tableSection) {
            Text("Misure").tag(0)
            Text("Serbatoio").tag(1)
            Text("Calendario").tag(2)
            Text("Costi").tag(3)
        }.pickerStyle(.segmented).frame(width: 460).padding()
        switch model.tableSection {
        case 0:
            Table(data.series.points) {
                TableColumn("Data e ora") { Text(stamp($0.at)) }
                TableColumn("Potenza W") { Text(value($0.powerW, digits: 0)) }
                TableColumn("Esterna °C") { Text(value($0.outdoorC)) }
                TableColumn("Nuvole %") { Text(value($0.cloudCover)) }
                TableColumn("Pioggia mm") { Text(value($0.precipitation, digits: 2)) }
            }
        case 1:
            Table(data.series.points) {
                TableColumn("Data e ora") { Text(stamp($0.at)) }
                TableColumn("Stima °C") { Text(value($0.shadowTankC)) }
                TableColumn("Richiesta °C") { Text(value($0.requiredC)) }
                TableColumn("Docce") { Text($0.need.map(String.init) ?? "n.d.") }
                TableColumn("Motivo") { Text($0.needReason ?? "n.d.") }
                TableColumn("Simulazione") { Text($0.shadowOn.map { $0 ? "Acceso" : "Spento" } ?? "n.d.") }
            }
        case 2:
            Table(Band.layout(model.events, in: data.domain)) {
                TableColumn("Evento") { Text($0.event.title) }
                TableColumn("Inizio") { Text(stamp($0.event.start)) }
                TableColumn("Fine") { Text(stamp($0.event.end)) }
            }
        default:
            Table(data.daily.days) {
                TableColumn("Giorno") { Text($0.day, format: .dateTime.day().month()) }
                TableColumn("Reale kWh") { Text(value($0.realKwh, digits: 2)) }
                TableColumn("Reale €") { Text(value($0.realEur, digits: 2)) }
                TableColumn("Ombra kWh") { Text(value($0.shadowKwh, digits: 2)) }
                TableColumn("Ombra €") { Text(value($0.shadowEur, digits: 2)) }
                TableColumn("Base kWh") { Text(value($0.baselineKwh, digits: 2)) }
                TableColumn("Risp. kWh") { Text(value($0.savedKwh, digits: 2)) }
                TableColumn("Risp. €") { Text(value($0.savedEur, digits: 2)) }
            }
        }
    }
}
