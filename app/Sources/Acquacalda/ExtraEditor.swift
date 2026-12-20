// ABOUTME: Edits one temporary shower reservation and previews it without a write.
// ABOUTME: Ignores superseded responses and distinguishes uncertain or unreachable targets.

import AcquacaldaCore
import SwiftUI

func extraInterval(_ start: Date, _ end: Date) -> String {
    start.formatted(.dateTime.locale(Locale(identifier: "it_IT")).day().month(.abbreviated).hour().minute())
        + " – " + end.formatted(date: Calendar.current.isDate(start, inSameDayAs: end) ? .omitted : .numeric,
                                time: .shortened)
}

@Observable @MainActor
final class ExtraEditorModel {
    var count: Int
    var scheduled: Bool
    var date: Date
    var result: ExtraPlan?
    var failed = false
    var completed: ExtraSelection?

    init(_ existing: ExtraReservation?) {
        count = existing?.count ?? 1
        let future = existing.flatMap { $0.start > Date() ? $0.start : nil }
        scheduled = future != nil
        date = future ?? Date().addingTimeInterval(3600)
    }
}

struct ExtraSelection: Equatable {
    let count: Int
    let date, update: Date?
}

struct ExtraEditor: View {
    let monitor: Monitor
    @Bindable var model: ExtraEditorModel
    let close: () -> Void

    private var selection: ExtraSelection {
        let minute = Calendar.current.dateInterval(of: .minute, for: model.date)?.start
        return ExtraSelection(count: model.count, date: model.scheduled ? minute : nil,
                              update: monitor.status?.now)
    }

    var body: some View {
        let choice = selection
        let plan = model.completed == choice ? model.result : nil
        VStack(alignment: .leading, spacing: 12) {
            Text("Docce extra").font(.title2.bold())
            Picker("Quantità", selection: $model.count) {
                Text("+1 doccia").tag(1)
                Text("+2 docce").tag(2)
            }
            .pickerStyle(.segmented).labelsHidden()
            Picker("Quando", selection: $model.scheduled) {
                Text("Subito").tag(false)
                Text("Per le…").tag(true)
            }
            .pickerStyle(.segmented).labelsHidden()
            if model.scheduled {
                let now = Date()
                DatePicker("Orario", selection: $model.date, in: now...now.addingTimeInterval(86400),
                           displayedComponents: [.date, .hourAndMinute]).labelsHidden()
            }
            Divider()
            if let plan {
                details(plan)
                if let data = plan.forecast, data.proposed != nil {
                    ForecastButton(monitor: monitor, preview: data,
                                   title: "+\(plan.count) extra · " + extraInterval(plan.start, plan.end), ends: plan.end)
                }
            } else if model.failed {
                Text("Anteprima non disponibile. Verifica servizio e orario.")
            } else {
                ProgressView("Calcolo in corso…").controlSize(.small)
            }
            Text("Solo simulazione per 2 ore dall’orario scelto. La presa resta invariata.")
                .font(.callout).foregroundStyle(.secondary)
            HStack {
                Button("Indietro", action: close).keyboardShortcut(.cancelAction)
                Spacer()
                Button(monitor.status?.extra == nil ? "Conferma" : "Sostituisci") {
                    monitor.reserveExtra(choice.count, at: choice.date)
                    monitor.showerManager = nil
                    close()
                }
                .buttonStyle(.borderedProminent)
                .disabled(plan?.canReserve != true || monitor.busy || monitor.status?.mode != "dry-run")
            }
        }
        .fixedSize(horizontal: false, vertical: true)
        .task(id: choice) {
            model.failed = false
            model.completed = nil
            do {
                try await Task.sleep(for: .milliseconds(200))
                let preview = try await monitor.client.extraShowers(count: choice.count, at: choice.date, preview: true)
                try Task.checkCancellation()
                model.result = preview
                model.completed = choice
            } catch {
                if !Task.isCancelled { model.failed = true }
            }
        }
    }

    @ViewBuilder private func details(_ p: ExtraPlan) -> some View {
        let total = p.total ?? p.target
        Text(total == 1 ? "1 doccia in totale" : "\(total) docce in totale").font(.headline)
        Text(extraInterval(p.start, p.end)).foregroundStyle(.secondary)
        if let decision = monitor.decision, !decision.stale, !decision.isUncertain, let ready = decision.showers {
            Text("Disponibili ora · " + ready.formatted(.number.precision(.fractionLength(1)).rounded(rule: .down)))
        }
        switch p.issue {
        case "capacity":
            Text("Con la temperatura d’ingresso stimata, il serbatoio pieno non basta. Riduci la richiesta.")
        case "timeout":
            Text("Il riscaldamento non basterebbe entro la scadenza. Scegli un orario più tardi.")
        case "uncertain":
            Text("Riserva incerta. Puoi confermare, ma tempi e costo non sono ancora stimabili.")
        case "stale":
            Text("Stima non aggiornata. Attendi una nuova lettura.")
        default:
            if let ready = p.readyAt {
                if ready > p.start {
                    Text("Riserva prevista · " + stamp(ready)).bold()
                    if model.scheduled { Text("L’orario scelto è troppo vicino.").font(.callout) }
                } else {
                    Text(model.scheduled ? "Riserva prevista in tempo" : "Riserva già sufficiente").bold()
                }
                Text("Riscaldamento fino alla riserva · \(p.heatingMinutes) min")
                Text("Costo extra fino a scadenza · \(p.extraEur, format: .currency(code: "EUR"))")
                Text("Stima senza altri prelievi.").font(.callout).foregroundStyle(.secondary)
            }
        }
    }
}
