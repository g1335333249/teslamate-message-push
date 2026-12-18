import SwiftUI
import MapKit
import UniformTypeIdentifiers

struct ExportDocument: FileDocument {
    static var readableContentTypes: [UTType] { [.data] }
    let bytes: Data
    init(_ data: Data) { bytes = data }
    init(configuration: ReadConfiguration) throws { bytes = configuration.file.regularFileContents ?? Data() }
    func fileWrapper(configuration: WriteConfiguration) throws -> FileWrapper { FileWrapper(regularFileWithContents: bytes) }
}

struct CSVShare: View {
    let title: String
    let rows: [[String]]
    @State private var file: ExportDocument?
    @State private var visible = false
    @State private var failure: String?

    static func encode(_ rows: [[String]]) -> Data {
        let lines = rows.map { row in
            row.map { cell in
                var text = cell.replacingOccurrences(of: "\"", with: "\"\"")
                if let first = cell.trimmingCharacters(in: .whitespacesAndNewlines).first,
                   "=+-@".contains(first), Double(cell) == nil { text = "'" + text }
                return "\"" + text + "\""
            }.joined(separator: ",")
        }
        return Data(("\u{FEFF}" + lines.joined(separator: "\r\n")).utf8)
    }

    var body: some View {
        Button {
            file = ExportDocument(Self.encode(rows))
            visible = true
        } label: { Label("导出\(title) CSV", systemImage: "square.and.arrow.up") }
        .fileExporter(isPresented: $visible, document: file, contentType: .commaSeparatedText, defaultFilename: title) { result in
            if case .failure(let error) = result { failure = error.localizedDescription }
            file = nil
        }
        if let failure { Text(failure).font(.footnote).foregroundStyle(.orange) }
    }
}

enum AtlasMode: String, CaseIterable {
    case overlay, heat, footprint, tracks
    var title: String {
        switch self {
        case .overlay: return "叠加"
        case .heat: return "热力"
        case .footprint: return "城市"
        case .tracks: return "导出"
        }
    }
}

struct Footprints: View {
    @EnvironmentObject var garage: Garage
    @State private var mode: AtlasMode = .overlay
    @State private var refresh = 0
    var body: some View {
        ScrollView {
            VStack(spacing: 16) {
                PeriodBar()
                Picker("展示方式", selection: $mode) {
                    ForEach(AtlasMode.allCases, id: \.self) { Text($0.title) }
                }.pickerStyle(.segmented)
                if !garage.enabled(mode.rawValue) {
                    EmptyState(text: "请先在功能设置中开启此功能")
                } else if garage.selected == 0 { EmptyState(text: "请先选择车辆") }
                else if garage.period.valid {
                    let period = garage.period
                    let params = period.query(garage.selected).merging(["view":mode.rawValue]) { _, v in v }
                    let key = "\(garage.selected)-\(mode.rawValue)-\(period.from)-\(period.to)-\(refresh)"
                    Remote(key: key) { client -> Atlas in
                        try await client.read("atlas", params)
                    } content: { data in
                        if mode == .footprint {
                            Cities(counts: data.Cities ?? [:])
                        } else if let trips = data.Trips, !trips.isEmpty {
                            Text("共 \(data.Count) 段行程 · 最近 \(trips.count) 段").font(.footnote).foregroundStyle(.secondary)
                            if mode == .tracks {
                                LazyVStack {
                                    ForEach(trips, id: \.ID) { trip in TrackRow(trip: trip, params: params) }
                                }
                            } else { RouteAtlas(trips: trips, heat: mode == .heat).id(key) }
                        } else { EmptyState() }
                    }
                }
            }.padding().frame(maxWidth: 780).frame(maxWidth: .infinity)
        }.navigationTitle("足迹地图").navigationBarTitleDisplayMode(.inline)
            .background(Color.paper.ignoresSafeArea()).toolbar { CarPicker() }
            .refreshable { refresh += 1 }
    }
}

struct Cities: View {
    @EnvironmentObject var garage: Garage
    let counts: [String:Int]
    var body: some View {
        Panel {
            SectionTitle(title: "城市足迹", detail: "按起终点统计")
            let names = counts.keys.sorted { (counts[$0] ?? 0) > (counts[$1] ?? 0) }
            if names.isEmpty { Text("暂无地点，可能已启用隐私保护。").foregroundStyle(.secondary) }
            ForEach(names, id: \.self) { name in
                LabeledContent(name, value: "\(counts[name] ?? 0) 段")
            }
            if garage.enabled("csv") && !names.isEmpty {
                CSVShare(title: "城市足迹", rows: [["城市","行程"]] + names.map { [$0, String(counts[$0] ?? 0)] })
            }
        }
    }
}

struct TrackRow: View {
    @EnvironmentObject var garage: Garage
    let trip: Atlas.Trip
    let params: [String:String]
    @State private var file: ExportDocument?
    @State private var filename = ""
    @State private var visible = false
    @State private var busy = false
    @State private var error: String?
    var body: some View {
        Panel {
            HStack {
                Metric(label: trip.Date, value: digits(trip.KM, 2), unit: "km")
                Menu("导出", systemImage: "arrow.down.doc") {
                    ForEach(["gpx","kml","geojson"], id: \.self) { format in
                        Button(format.uppercased()) { Task { await export(format) } }
                    }
                }.disabled(busy)
            }
            if let error { Text(error).font(.footnote).foregroundStyle(.orange) }
        }.fileExporter(isPresented: $visible, document: file, contentType: .data, defaultFilename: filename) { result in
            if case .failure(let error) = result { self.error = error.localizedDescription }
            file = nil
        }
    }
    private func export(_ format: String) async {
        guard let client = garage.client else { return }
        busy = true
        defer { busy = false }
        var query = params
        query["trip"] = String(trip.ID)
        query["format"] = format
        do {
            let data = try await client.data("atlas", query)
            filename = "trip-\(trip.ID)." + format
            file = ExportDocument(data)
            error = nil
            visible = true
        } catch { self.error = error.localizedDescription }
    }
}

struct RouteAtlas: View {
    @AppStorage(MapCoordinates.preference) private var correctMap = MapCoordinates.defaultCorrection
    struct Segment: Identifiable {
        let id: Int
        let trip: Int
        let points: [CLLocationCoordinate2D]
    }
    struct Spot: Identifiable {
        let id: String
        let point: CLLocationCoordinate2D
        let strength: Double
    }
    let trips: [Atlas.Trip]
    let heat: Bool
    @State private var hidden: Set<Int> = []
    @State private var lines: [Segment] = []
    @State private var spots: [Spot] = []
    private let palette: [Color] = [.teal, .indigo, .orange, .pink, .blue, .green]

    static func segments(_ trips: [Atlas.Trip], map: MapCoordinates = MapCoordinates(correct: false)) -> [Segment] {
        var result: [Segment] = []
        for trip in trips {
            var line: [CLLocationCoordinate2D] = []
            func finish() {
                if line.count > 1 { result.append(Segment(id: result.count, trip: trip.ID, points: line)) }
                line = []
            }
            for point in trip.Points ?? [] {
                if point.gap == true { finish() }
                guard let coord = map.point(point.p) else { finish(); continue }
                line.append(coord)
            }
            finish()
        }
        return result
    }

    static func density(_ trips: [Atlas.Trip], map: MapCoordinates) -> [Spot] {
        var cells: [String:(CLLocationCoordinate2D, Int)] = [:]
        for t in trips {
            for p in t.Points ?? [] {
                guard let coord = map.point(p.p) else { continue }
                let key = "\(Int((p.p[0]*500).rounded()))/\(Int((p.p[1]*500).rounded()))"
                cells[key] = (coord, (cells[key]?.1 ?? 0) + 1)
            }
        }
        let peak = Double(cells.values.map { $0.1 }.max() ?? 1)
        return cells.sorted { $0.value.1 > $1.value.1 }.prefix(1200).map { key, value in
            Spot(id: key, point: value.0, strength: log1p(Double(value.1)) / log1p(peak))
        }
    }

    var body: some View {
        if lines.isEmpty && spots.isEmpty { EmptyState(text: "暂无可见轨迹点") }
        else {
            Map {
                ForEach(lines) { segment in
                    if !hidden.contains(segment.trip) {
                        MapPolyline(coordinates: segment.points)
                            .stroke(palette[segment.trip % palette.count].opacity(0.84), lineWidth: 4)
                    }
                }
                ForEach(spots) { spot in
                    MapCircle(center: spot.point, radius: 100 + spot.strength * 160)
                        .foregroundStyle(Color(hue: (1 - spot.strength) * 0.4, saturation: 0.95, brightness: 0.94).opacity(0.5))
                }
            }.mapControls { MapCompass(); MapScaleView() }
                .frame(height: 390).clipShape(RoundedRectangle(cornerRadius: 24))
            if heat {
                Text("由绿至红表示采样点密度，最多显示密度最高的 1200 个区域。").font(.caption).foregroundStyle(.secondary)
            } else {
                Panel {
                    SectionTitle(title: "显示路线", detail: "隐私区域及采样缺口会断开")
                    ForEach(trips, id: \.ID) { trip in
                        Toggle("\(trip.Date)  ·  \(digits(trip.KM)) km", isOn: Binding(get: { !hidden.contains(trip.ID) }, set: { show in
                            if show { hidden.remove(trip.ID) } else { hidden.insert(trip.ID) }
                        })).tint(palette[trip.ID % palette.count])
                    }
                }
            }
        }
        Color.clear.frame(height: 1).task(id: correctMap) {
            let map = MapCoordinates(correct: correctMap)
            if heat { spots = Self.density(trips, map: map) } else { lines = Self.segments(trips, map: map) }
        }
    }
}
