// ABOUTME: Aligned temperature, reserve, heating and cost charts for a dry-run forecast.
// ABOUTME: Compares two schedules without mixing axes or treating a reservation as a draw.

import AcquacaldaCore
import Charts
import SwiftUI

extension Forecast: PlotRange {
    var domain: ClosedRange<Date> { from...to }
    var dates: [Date] { (0...6).map { from.addingTimeInterval(Double($0) * 14400) } }
    var hourly: Bool { true }
}

private enum Measure {
    case temperature, available, requested, cost

    func number(_ p: ForecastPoint) -> Double? {
        switch self {
        case .temperature: p.tankC
        case .available: p.showers
        case .requested: Double(p.need)
        case .cost: p.eur
        }
    }

    func label(_ p: ForecastPoint) -> String {
        switch self {
        case .temperature: value(p.tankC) + " °C"
        case .available: readyCount(p.showers)
        case .requested: String(p.need)
        case .cost: value(p.eur, digits: 2) + " €"
        }
    }
}

private struct Trace {
    let name: String
    let run: Scenario
    let measure: Measure

    func text(at date: Date) -> String {
        guard let point = run.sample(at: date) else { return "n.d." }
        return name + " " + measure.label(point)
    }
}

struct ForecastCharts: View {
    let data: Forecast
    let current, selected: Scenario
    @Bindable var model: ForecastModel
    private let colors: [Color] = [.blue, .orange]
    private var focus: Date { model.hover ?? data.from }
    private var runs: [Scenario] { [current] + [data.proposed].compactMap { $0 } }

    private func comparison(_ measure: Measure) -> [Trace] {
        runs.enumerated().map { index, run in
            Trace(name: index == 0 ? "Programma" : "Anteprima", run: run, measure: measure)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            trace("Temperatura del serbatoio", lines: comparison(.temperature), height: 110)
            let suffix = data.proposed == nil ? "" : (model.proposed ? " · anteprima" : " · programma")
            trace("Docce" + suffix, lines: [Trace(name: "Pronte", run: selected, measure: .available),
                                          Trace(name: "Richieste", run: selected, measure: .requested)], height: 92)
            heating
            trace("Costo cumulato", lines: comparison(.cost), height: 84)
        }
        .monospacedDigit()
    }

    private func trace(_ heading: String, lines: [Trace], height: CGFloat) -> some View {
        VStack(spacing: 5) {
            HStack(spacing: 12) {
                Text(heading).font(.headline)
                Spacer()
                Text(stamp(focus)).foregroundStyle(.secondary)
                ForEach(lines.indices, id: \.self) { i in
                    HStack(spacing: 5) {
                        if lines.count > 1 {
                            RoundedRectangle(cornerRadius: 2).fill(colors[i]).frame(width: 14, height: 5)
                        }
                        Text(lines[i].text(at: focus)).fontWeight(.medium)
                    }
                }
            }
            Chart {
                ForEach(lines.indices, id: \.self) { i in
                    let line = lines[i]
                    ForEach(line.run.points) { p in
                        if let y = line.measure.number(p) {
                            LineMark(x: .value("Ora", p.at), y: .value(heading, y),
                                     series: .value("Serie", line.name))
                                .interpolationMethod(line.measure == .requested ? .stepEnd : .linear)
                                .foregroundStyle(colors[i])
                                .lineStyle(StrokeStyle(lineWidth: 2, dash: i == 0 ? [] : [6, 3]))
                        }
                    }
                }
            }
            .chartYScale(domain: .automatic(includesZero: lines.first?.measure != .temperature))
            .modifier(AlignedPlot(data: data, hover: $model.hover, height: height) { date in
                lines.map { $0.text(at: date) }.joined(separator: " · ")
            })
        }
    }

    private var heating: some View {
        let windows = runs.map(\.heating)
        return VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("Accensioni simulate").font(.headline)
                Spacer()
                if let p = selected.sample(at: focus) {
                    Text(stamp(focus)).foregroundStyle(.secondary)
                    Text((p.on ? "Acceso" : "Spento") + " · " + p.reason)
                }
            }
            Chart {
                ForEach(windows.indices, id: \.self) { i in
                    ForEach(windows[i], id: \.start) { interval in
                        let y = Double(windows.count - i - 1)
                        RectangleMark(xStart: .value("Da", interval.start), xEnd: .value("A", interval.end),
                                      yStart: .value("Riga", y + 0.1), yEnd: .value("Riga", y + 0.9))
                            .foregroundStyle(colors[i].opacity(0.75)).cornerRadius(3)
                    }
                }
            }
            .chartYScale(domain: 0...Double(windows.count))
            .modifier(AlignedPlot(data: data, hover: $model.hover, height: CGFloat(windows.count) * 22, numeric: false) { date in
                let p = selected.sample(at: date)
                return (p?.on == true ? "Acceso" : "Spento") + " · " + (p?.reason ?? "n.d.")
            })
            ForEach(windows.indices, id: \.self) { i in
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    if windows.count > 1 {
                        RoundedRectangle(cornerRadius: 2).fill(colors[i]).frame(width: 14, height: 5)
                        Text(i == 0 ? "Programma" : "Anteprima").fontWeight(.medium)
                    }
                    Text(windows[i].isEmpty ? "Nessuna accensione prevista" :
                            windows[i].map { extraInterval($0.start, $0.end) }.joined(separator: "   ·   "))
                }
                .font(.callout)
            }
        }
    }
}
