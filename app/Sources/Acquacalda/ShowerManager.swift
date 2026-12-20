// ABOUTME: Lists ordinary shower quantities and reversible changes for today and tomorrow.
// ABOUTME: Previews a single cancellation or postponement before enabling confirmation.

import AcquacaldaCore
import SwiftUI

@Observable @MainActor
final class ShowerManagerModel {
    var agenda: ShowerAgenda?
    var source: ShowerWindow?
    var postpone = true
    var date = Date()
    var preview: ChangePlan?
    var completed: ShowerSelection?
    var error: String?

    func select(_ window: ShowerWindow) {
        let now = Date()
        let next = agenda?.tomorrowMorning(after: window, now: now)
        date = next ?? window.end
        postpone = date <= now.addingTimeInterval(48 * 3600)
        completed = nil
        error = nil
        source = window
    }
}

struct ShowerSelection: Equatable {
    let source: ShowerWindow
    let to, update: Date?
}

struct ShowerManager: View {
    let monitor: Monitor
    @Bindable var model: ShowerManagerModel

    private var disabled: Bool { monitor.busy || monitor.status?.mode != "dry-run" }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let source = model.source {
                editor(source)
            } else {
                agenda
            }
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    private var agenda: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Gestisci docce").font(.title2.bold())
            Button {
                monitor.extraEditor = ExtraEditorModel(monitor.status?.extra)
            } label: {
                Label(monitor.status?.extra == nil ? "Docce extra…" : "Modifica docce extra…",
                      systemImage: "plus.circle").frame(maxWidth: .infinity)
            }
            .disabled(disabled)
            Divider()
            Text("Docce programmate").font(.headline)
            if let error = model.error {
                Text(error)
            } else if let a = model.agenda {
                if a.windows.isEmpty { Text("Nessuna fascia per oggi o domani.") }
                if !a.windows.isEmpty || !a.changes.isEmpty {
                    ViewThatFits(in: .vertical) {
                        rows(a)
                        ScrollView { rows(a) }.frame(height: 320)
                    }
                    .frame(maxHeight: 320)
                    .disabled(disabled)
                }
            } else {
                ProgressView("Carico le fasce…").controlSize(.small)
            }
            Text("Solo simulazione. Il calendario resta invariato.").font(.callout).foregroundStyle(.secondary)
            Button("Indietro") { monitor.showerManager = nil }.keyboardShortcut(.cancelAction)
        }
        .task(id: monitor.status?.now) {
            do {
                let latest = try await monitor.client.showers()
                try Task.checkCancellation()
                model.agenda = latest
                model.error = nil
            } catch {
                if !Task.isCancelled { model.error = "Fasce non disponibili. Verifica il servizio." }
            }
        }
    }

    private func rows(_ a: ShowerAgenda) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            ForEach(a.windows) { w in
                HStack {
                    VStack(alignment: .leading) {
                        Text(extraInterval(w.start, w.end)).monospacedDigit()
                        if w.total == w.remaining {
                            Text(w.remaining == 1 ? "1 doccia" : "\(w.remaining) docce")
                                .font(.callout).foregroundStyle(.secondary)
                        } else {
                            let when = w.start <= Date() ? "ora" : "all’inizio"
                            Text("\(w.remaining) di base · \(w.total) \(when)")
                                .font(.callout).foregroundStyle(.secondary)
                        }
                    }
                    Spacer()
                    Button("Modifica") { model.select(w) }.disabled(w.remaining == 0)
                }
            }
            if !a.changes.isEmpty {
                Divider()
                Text("Modifiche attive").font(.headline)
                ForEach(a.changes) { change in
                    HStack {
                        VStack(alignment: .leading) {
                            Text(change.to == nil ? "1 annullata" : "1 posticipata").bold()
                            Text(extraInterval(change.start, change.end))
                            if let to = change.to { Text("→ " + stamp(to) + " · 2 ore") }
                        }
                        .font(.callout)
                        Spacer()
                        Button("Ripristina") {
                            monitor.restoreChange(change.id)
                            monitor.showerManager = nil
                        }
                    }
                }
            }
        }
        .padding(.vertical, 4)
        .padding(.horizontal, 3)
    }

    private func editor(_ source: ShowerWindow) -> some View {
        let now = Date()
        let limit = now.addingTimeInterval(48 * 3600)
        let selection = ShowerSelection(source: source, to: model.postpone ? model.date : nil,
                                        update: monitor.status?.now)
        let plan = selection == model.completed ? model.preview : nil
        return VStack(alignment: .leading, spacing: 12) {
            Text("Modifica una doccia").font(.title2.bold())
            Text(extraInterval(source.start, source.end)).monospacedDigit()
            Picker("Azione", selection: $model.postpone) {
                Text("Posticipa").tag(true)
                Text("Annulla doccia").tag(false)
            }
            .pickerStyle(.segmented).labelsHidden()
            if model.postpone {
                if source.end <= limit {
                    DatePicker("Nuovo orario", selection: $model.date, in: source.end...limit,
                               displayedComponents: [.date, .hourAndMinute]).labelsHidden()
                    if let morning = model.agenda?.tomorrowMorning(after: source, now: now) {
                        Button("Domani mattina") { model.date = morning }
                    }
                } else {
                    Text("Puoi posticipare entro 48 ore da adesso.")
                }
            }
            Divider()
            if let plan {
                details(plan)
                if let data = plan.forecast, data.proposed != nil {
                    let change = plan.to.map { "Posticipo a " + stamp($0) } ?? "Annullamento"
                    ForecastButton(monitor: monitor, preview: data,
                                   title: change + " · da " + extraInterval(plan.start, plan.end),
                                   ends: plan.to?.addingTimeInterval(7200) ?? plan.end)
                } else if plan.forecast?.issue != nil {
                    Text("Confronto non disponibile con la stima attuale.").font(.callout)
                }
            } else if let error = model.error {
                Text(error)
            } else {
                ProgressView("Calcolo in corso…").controlSize(.small)
            }
            Text("Solo simulazione. Puoi ripristinare la modifica fino alla scadenza.")
                .font(.callout).foregroundStyle(.secondary)
            HStack {
                Button("Indietro") {
                    model.error = nil
                    model.source = nil
                }
                .keyboardShortcut(.cancelAction)
                Spacer()
                Button(model.postpone ? "Conferma spostamento" : "Annulla 1 doccia") {
                    monitor.applyChange(source, to: selection.to)
                    monitor.showerManager = nil
                }
                .buttonStyle(.borderedProminent)
                .disabled(disabled || plan?.canConfirm != true)
            }
        }
        .task(id: selection) {
            model.error = nil
            model.completed = nil
            do {
                try await Task.sleep(for: .milliseconds(200))
                let result = try await monitor.client.changeShower(source, to: selection.to, preview: true)
                try Task.checkCancellation()
                model.preview = result
                model.completed = selection
            } catch {
                if !Task.isCancelled {
                    model.error = (error as? ClientError) == .http(409)
                        ? "Fascia cambiata. Torna indietro e scegli di nuovo."
                        : "Anteprima non disponibile. Verifica servizio e orario."
                }
            }
        }
    }

    @ViewBuilder private func details(_ plan: ChangePlan) -> some View {
        let when = plan.start <= Date() ? "ora" : "a inizio fascia"
        Text("Riserva \(when) · \(plan.before) → \(plan.after)").font(.headline)
        if let to = plan.to {
            Text("+1 per 2 ore · " + extraInterval(to, to.addingTimeInterval(7200)))
            Text("Totale al nuovo orario · \(plan.target)").bold()
            switch plan.issue {
            case "stale": Text("Stima non aggiornata. Attendi una nuova lettura.")
            case "capacity": Text("Il serbatoio non basta. Scegli un altro orario.")
            case "timeout": Text("La riserva non sarebbe pronta entro due ore. Prova più tardi.")
            case "uncertain": Text("Riserva incerta. Puoi confermare senza una previsione dei tempi.")
            default:
                if let ready = plan.readyAt {
                    Text(ready > to ? "Riserva in ritardo · " + stamp(ready) : "Riserva prevista in tempo")
                    Text("Stima senza altri prelievi.").font(.callout).foregroundStyle(.secondary)
                }
            }
        } else {
            Text("Una doccia in meno solo per questa fascia.")
        }
    }
}
