// ABOUTME: Aligned Swift Charts with a shared hover cursor and separate axes for each unit.
// ABOUTME: Shows missing samples as gaps and labels values outside the plot to avoid collisions.

import AcquacaldaCore
import Charts
import SwiftUI

private let colors: [Color] = [.blue, .orange, .teal]
private let gutter: CGFloat = 56

private struct Metric {
    let name: String
    let key: KeyPath<Sample, Double?>
}

struct Dashboard: View {
    let data: Snapshot
    @Bindable var model: HistoryModel

    private var focus: Sample? { data.sample(at: model.hover) }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            heading("Potenza e meteo", systemImage: "bolt")
            trace("Potenza media", "W", [Metric(name: "Potenza", key: \.powerW)], height: 110)
            trace("Temperatura esterna", "°C", [Metric(name: "Esterna", key: \.outdoorC)], height: 66)
            trace("Nuvolosità", "%", [Metric(name: "Nuvole", key: \.cloudCover)], height: 58)
            trace("Pioggia oraria", "mm", [Metric(name: "Pioggia", key: \.precipitation)], height: 58)
            if data.series.warnings?.isEmpty == false {
                Text("Alcuni dati meteo non sono disponibili.").foregroundStyle(.secondary)
            }
            Divider()
            heading("Serbatoio ombra · ricostruzione storica", systemImage: "thermometer.medium")
            trace("Temperatura", "°C", [Metric(name: "Stima", key: \.shadowTankC),
                                       Metric(name: "Richiesta", key: \.requiredC)], height: 148)
            HStack {
                RoundedRectangle(cornerRadius: 2).fill(.secondary.opacity(0.17)).frame(width: 20, height: 12)
                Text("Fascia di risparmio")
                Spacer()
                if let need = focus?.need {
                    Text("Docce richieste \(need) · \(focus?.needReason ?? "n.d.")")
                }
            }.font(.callout).foregroundStyle(.secondary)
            Divider()
            heading("Calendario", systemImage: "calendar")
            calendar
            Divider()
            heading("Costi giornalieri", systemImage: "eurosign.circle")
            costs
        }
        .monospacedDigit()
    }

    private func heading(_ name: String, systemImage: String) -> some View {
        HStack {
            Label(name, systemImage: systemImage).font(.title3.weight(.semibold))
            Spacer()
            Text(stamp(data.series.from) + " – " + stamp(data.series.to))
                .font(.callout).foregroundStyle(.secondary)
        }
    }

    private func trace(_ name: String, _ unit: String, _ metrics: [Metric], height: CGFloat) -> some View {
        let segments = metrics.map { data.series.segments($0.key) }
        let shaded = metrics.count > 1 ? data.series.lowNeed : []
        return VStack(spacing: 5) {
            HStack {
                Text(name + " · " + unit).fontWeight(.medium)
                Spacer()
                if model.hover != nil, let at = focus?.at { Text(stamp(at)).foregroundStyle(.secondary) }
                ForEach(metrics.indices, id: \.self) { i in
                    let metric = metrics[i]
                    let point = model.hover == nil ? segments[i].last?.last : focus
                    readout(metrics.count > 1 ? metric.name : "", point?[keyPath: metric.key], i, unit)
                }
            }
            Chart {
                ForEach(shaded, id: \.lowerBound) { range in
                    RectangleMark(xStart: .value("Da", range.lowerBound), xEnd: .value("A", range.upperBound))
                        .foregroundStyle(.secondary.opacity(0.14))
                }
                ForEach(metrics.indices, id: \.self) { i in
                    ForEach(segments[i].indices, id: \.self) { j in
                        let segment = segments[i][j]
                        ForEach(segment) { p in
                            if let y = p[keyPath: metrics[i].key] {
                                if segment.count == 1 {
                                    PointMark(x: .value("Ora", p.at), y: .value(unit, y))
                                        .foregroundStyle(colors[i]).symbolSize(12)
                                } else {
                                    LineMark(x: .value("Ora", p.at), y: .value(unit, y),
                                             series: .value("Tratto", "\(i).\(j)"))
                                        .lineStyle(StrokeStyle(lineWidth: 2, dash: i == 0 ? [] : [6, 3]))
                                        .foregroundStyle(colors[i])
                                }
                            }
                        }
                    }
                }
            }
            .chartYScale(domain: .automatic(includesZero: unit != "°C"))
            .modifier(AlignedPlot(data: data, hover: $model.hover, height: height, tooltip: { at in
                let sample = data.sample(at: at)
                return metrics.map { $0.name + " " + value(sample?[keyPath: $0.key], digits: 2) + " " + unit }.joined(separator: " · ")
            }))
            .overlay {
                if segments.allSatisfy(\.isEmpty) { Text("Nessuna misura").foregroundStyle(.secondary) }
            }
        }
    }

    private func readout(_ name: String, _ number: Double?, _ index: Int, _ unit: String) -> some View {
        HStack(spacing: 5) {
            if !name.isEmpty {
                RoundedRectangle(cornerRadius: 2).fill(colors[index]).frame(width: 13, height: 5)
                Text(name)
            }
            Text(value(number, digits: unit == "€" || unit == "mm" ? 2 : 1) + (number == nil ? "" : " " + unit))
                .fontWeight(.medium)
        }
    }

    private var calendar: some View {
        let bands = Band.layout(model.events, in: data.domain)
        let lanes = (bands.map(\.lane).max() ?? 0) + 1
        let hits = bands.filter { $0.start <= (model.hover ?? .distantPast) && $0.end > (model.hover ?? .distantPast) }
        return VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(bands.isEmpty ? "Nessun evento nel periodo" : "Eventi · \(bands.count)")
                Spacer()
                if let hover = model.hover {
                    Text(stamp(hover))
                    Text(hits.map(\.event.title).joined(separator: " · ")).lineLimit(1)
                }
            }
            Chart(bands) { band in
                RectangleMark(xStart: .value("Inizio", band.start), xEnd: .value("Fine", band.end),
                              yStart: .value("Riga", Double(band.lane) + 0.1),
                              yEnd: .value("Riga", Double(band.lane) + 0.9))
                    .foregroundStyle(colors[0].opacity(0.7)).cornerRadius(3)
                    .accessibilityLabel(band.event.title)
            }
            .chartYScale(domain: 0...Double(lanes))
            .modifier(AlignedPlot(data: data, hover: $model.hover, height: max(42, CGFloat(lanes) * 20), numeric: false, tooltip: { date in
                bands.filter { $0.start <= date && $0.end > date }.map(\.event.title).joined(separator: " · ")
            }))
        }
    }

    private var costs: some View {
        let days = data.daily.days
        let selected = days.last { $0.day <= (model.hover ?? data.series.to) }
        let keys: [KeyPath<Day, Double?>] = [\.realEur, \.shadowEur, \.savedEur]
        let labels = ["Reale", "Ombra", "Risparmio"]
        let savings = days.compactMap(\.savedEur)
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 14) {
                if let day = selected?.day { Text(day, format: .dateTime.day().month(.wide)) }
                Spacer()
                ForEach(keys.indices, id: \.self) { i in
                    readout(labels[i], selected?[keyPath: keys[i]], i, "€")
                }
            }
            Chart(days) { day in
                let start = max(day.day, data.series.from)
                let end = min(Calendar.current.date(byAdding: .day, value: 1, to: day.day)!, data.series.to)
                let slot = end.timeIntervalSince(start) / 4
                ForEach(keys.indices, id: \.self) { index in
                    if let cost = day[keyPath: keys[index]] {
                        let x = start.addingTimeInterval((Double(index) + 0.5) * slot)
                        RectangleMark(xStart: .value("Inizio", x), xEnd: .value("Fine", x.addingTimeInterval(slot * 0.92)),
                                      yStart: .value("Zero", 0.0), yEnd: .value("Euro", cost))
                            .foregroundStyle(colors[index]).cornerRadius(2)
                            .accessibilityLabel(labels[index])
                    }
                }
            }
            .modifier(AlignedPlot(data: data, hover: $model.hover, height: 156, tooltip: { at in
                let day = days.last { $0.day <= at }
                return "Risparmio " + value(day?.savedEur, digits: 2) + " €"
            }))
            Text("Risparmio nel periodo · " + (savings.isEmpty ? "n.d." : value(savings.reduce(0, +), digits: 2) + " €"))
                .font(.headline)
            Text("Confronto con il sempre acceso simulato a parità di calore finale. I giorni ai bordi possono essere parziali.")
                .foregroundStyle(.secondary)
            if data.daily.approximate { Text("Stima approssimativa per lacune nelle letture.") }
        }
    }
}

protocol PlotRange {
    var domain: ClosedRange<Date> { get }
    var dates: [Date] { get }
    var hourly: Bool { get }
}

extension Snapshot: PlotRange {
    var hourly: Bool { span == .day }
}

struct AlignedPlot: ViewModifier {
    let data: any PlotRange
    @Binding var hover: Date?
    let height: CGFloat
    var numeric = true
    let tooltip: (Date) -> String

    func body(content: Content) -> some View {
        VStack(spacing: 4) {
            content
                .chartXScale(domain: data.domain, range: .plotDimension(startPadding: 0, endPadding: 0))
                .chartXAxis {
                    AxisMarks(values: data.dates) { _ in
                        AxisGridLine().foregroundStyle(.secondary.opacity(0.14))
                    }
                }
                .chartYAxis {
                    if numeric {
                        AxisMarks(position: .leading, values: .automatic(desiredCount: height < 90 ? 2 : 4)) { tick in
                            AxisGridLine().foregroundStyle(.secondary.opacity(0.2))
                            AxisValueLabel {
                                if let y = tick.as(Double.self) {
                                    Text(y, format: .number.precision(.fractionLength(0...2)))
                                        .frame(width: gutter - 5, alignment: .trailing)
                                }
                            }
                        }
                    }
                }
                .chartLegend(.hidden)
                .chartOverlay { proxy in
                    GeometryReader { geo in
                        if let frame = proxy.plotFrame {
                            let rect = geo[frame]
                            if let hover, let x = proxy.position(forX: hover) {
                                Rectangle().fill(.primary.opacity(0.45)).frame(width: 1, height: rect.height)
                                    .position(x: rect.minX + x, y: rect.midY).allowsHitTesting(false)
                                Text(tooltip(hover)).font(.callout).lineLimit(1)
                                    .padding(.horizontal, 8).padding(.vertical, 4)
                                    .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 6))
                                    .frame(width: 310)
                                    .position(x: rect.minX + x + (x < rect.width / 2 ? 160 : -160), y: rect.midY)
                                    .allowsHitTesting(false)
                            }
                            Color.clear.contentShape(Rectangle()).onContinuousHover { phase in
                                switch phase {
                                case .active(let p):
                                    hover = rect.contains(p) ? proxy.value(atX: p.x - rect.minX, as: Date.self) : nil
                                case .ended: hover = nil
                                }
                            }
                        }
                    }
                }
                .padding(.leading, numeric ? 0 : gutter)
                .frame(height: height)
            GeometryReader { geo in
                ForEach(data.dates, id: \.self) { date in
                    let fraction = date.timeIntervalSince(data.domain.lowerBound) / data.domain.upperBound.timeIntervalSince(data.domain.lowerBound)
                    Group {
                    if data.hourly {
                        Text(date, format: .dateTime.hour().minute())
                    } else {
                        Text(date, format: .dateTime.day().month(.abbreviated))
                    }
                    }
                    .position(x: max(20, min(geo.size.width - 20, fraction * geo.size.width)), y: 8)
                }
            }
            .frame(height: 16)
            .font(.caption).foregroundStyle(.secondary).padding(.leading, gutter)
        }
    }
}
