import SwiftUI
import Charts

extension Color {
    static let ink = Color(red: 0.025, green: 0.10, blue: 0.16)
    static let glow = Color(red: 0.40, green: 1, blue: 0.81)
    static let forest = Color(uiColor: UIColor { traits in
        traits.userInterfaceStyle == .dark
            ? UIColor(red: 0.35, green: 0.91, blue: 0.75, alpha: 1)
            : UIColor(red: 0.01, green: 0.45, blue: 0.39, alpha: 1)
    })
    static let paper = Color(uiColor: .systemGroupedBackground)
    static let panel = Color(uiColor: .secondarySystemGroupedBackground)
}

struct Emblem: View {
    var body: some View {
        ZStack {
            Circle().trim(from: 0.14, to: 0.86)
                .stroke(Color.glow, style: StrokeStyle(lineWidth: 3, lineCap: .round))
                .rotationEffect(.degrees(90))
            Image(systemName: "location.north.fill").font(.title2).foregroundStyle(.white).offset(y: 2)
        }
        .frame(width: 40, height: 40)
        .padding(9).background(Color.ink, in: RoundedRectangle(cornerRadius: 17))
        .accessibilityHidden(true)
    }
}

struct Contours: View {
    var body: some View {
        Canvas { context, size in
            for i in 0..<36 {
                var p = Path()
                let y = size.height * 0.52 + CGFloat(i) * 6
                p.move(to: CGPoint(x: -5, y: y))
                p.addCurve(to: CGPoint(x: size.width + 5, y: y - 60), control1: CGPoint(x: size.width * 0.55, y: y + 190),
                           control2: CGPoint(x: size.width * 0.70, y: y - 180 + CGFloat(i) * 3))
                context.stroke(p, with: .color(.glow.opacity(0.13)), lineWidth: 0.85)
            }
        }.accessibilityHidden(true)
    }
}

struct Panel<Content: View>: View {
    @ViewBuilder var content: () -> Content
    var body: some View {
        VStack(alignment: .leading, spacing: 14, content: content)
            .padding(18).frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.panel, in: RoundedRectangle(cornerRadius: 23))
            .shadow(color: .black.opacity(0.035), radius: 10, y: 4)
    }
}

struct Metric: View {
    let label: String
    let value: String
    var unit = ""
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(label).foregroundStyle(.secondary).font(.caption)
            HStack(alignment: .firstTextBaseline, spacing: 3) {
                Text(value).font(.system(.title3, design: .rounded, weight: .semibold)).monospacedDigit()
                if !unit.isEmpty { Text(unit).font(.caption2).foregroundStyle(.secondary) }
            }.lineLimit(1).minimumScaleFactor(0.62)
        }.frame(maxWidth: .infinity, alignment: .leading)
    }
}

struct SectionTitle: View {
    let title: String
    var detail: String = ""
    var body: some View {
        HStack {
            Text(title).font(.headline)
            Spacer()
            if !detail.isEmpty { Text(detail).font(.caption).foregroundStyle(.secondary) }
        }
    }
}

struct MenuLine: View {
    let title, icon: String
    var color: Color = .forest
    var body: some View {
        Label {
            Text(title).foregroundStyle(.primary)
        } icon: {
            Image(systemName: icon).font(.system(size: 15, weight: .semibold))
                .frame(width: 32, height: 32)
                .foregroundStyle(color).background(color.opacity(0.11), in: RoundedRectangle(cornerRadius: 10))
        }
    }
}

struct CarPicker: View {
    @EnvironmentObject var garage: Garage
    var body: some View {
        Menu {
            ForEach(garage.overview?.cars ?? []) { car in
                Button { garage.select(car.id) } label: {
                    Label(car.name, systemImage: car.id == garage.selected ? "checkmark" : "car.side")
                }
            }
        } label: {
            HStack(spacing: 5) {
                Text(garage.car?.name ?? "暂无车辆").lineLimit(1)
                Image(systemName: "chevron.up.chevron.down").font(.caption2)
            }.font(.subheadline.weight(.semibold))
        }.disabled((garage.overview?.cars.count ?? 0) < 2)
    }
}

struct PeriodBar: View {
    @EnvironmentObject var garage: Garage
    var body: some View {
        HStack(spacing: 5) {
            DatePicker("从", selection: $garage.period.start, displayedComponents: .date)
            Text("至").font(.caption).foregroundStyle(.secondary)
            DatePicker("至", selection: $garage.period.end, displayedComponents: .date)
            Spacer()
            Menu("快捷") {
                ForEach(["今天","昨天","本周","上周","本月","上月","今年"],id:\.self) { name in
                    Button(name){garage.period=Period.quick(name,today:garage.today)}
                }
            }.font(.footnote.bold())
        }
        .labelsHidden().datePickerStyle(.compact)
        .environment(\.locale, Locale(identifier: "zh_CN"))
        .frame(maxWidth: .infinity)
        if !garage.period.valid {
            Text("请选择先后顺序正确且不超过一年的日期。").foregroundStyle(.orange).font(.footnote)
        }
    }
}

struct EmptyState: View {
    var text = "这段时间暂无记录"
    var body: some View {
        ContentUnavailableView(text, systemImage: "tray")
    }
}

// Each load has an identity. A slow response cannot replace a newer car or date selection.
struct Remote<Value, Content: View>: View {
    let key: String
    let load: @MainActor (AdminClient) async throws -> Value
    @ViewBuilder let content: (Value) -> Content
    @EnvironmentObject private var garage: Garage
    @State private var value: Value?
    @State private var failure: String?
    @State private var attempt = 0

    var body: some View {
        Group {
            if let failure {
                ContentUnavailableView {
                    Label("暂时无法读取", systemImage: "wifi.exclamationmark")
                } description: { Text(failure) } actions: {
                    Button("重试") { attempt += 1 }
                }
            } else if let value {
                content(value)
            } else {
                Panel { ForEach(0..<3,id:\.self) { i in
                    RoundedRectangle(cornerRadius:7).fill(Color.secondary.opacity(0.12)).frame(height:i==0 ? 28:48)
                }}.overlay(ProgressView()).accessibilityLabel("正在读取")
            }
        }
        .task(id: "\(key):\(attempt)") {
            guard let service = garage.client else { return }
            failure = nil
            value = nil
            do {
                let result = try await load(service)
                try Task.checkCancellation()
                value = result
            } catch {
                if !Task.isCancelled { failure = error.localizedDescription }
            }
        }
    }
}

struct SeriesChart: View {
    let numbers: [Double?]
    let labels: [String]
    var unit: String
    @State private var cursor: Int?
    var body: some View {
        if numbers.compactMap({ $0 }).isEmpty {
            Text("暂无有效采样").font(.subheadline).foregroundStyle(.secondary)
        } else {
            Chart {
                ForEach(numbers.indices, id: \.self) { i in
                    if let n = numbers[i] {
                        BarMark(x: .value("采样", i), y: .value(unit, n))
                            .foregroundStyle(i == cursor ? Color.orange : Color.forest)
                            .cornerRadius(4)
                    }
                }
            }
            .chartXSelection(value: $cursor)
            .chartXAxis(.hidden).frame(height: 155)
            HStack {
                Text(labels.first ?? "")
                Spacer()
                if let cursor, numbers.indices.contains(cursor), labels.indices.contains(cursor) {
                    Text("\(labels[cursor]) · \(digits(numbers[cursor], 2)) \(unit)").foregroundStyle(Color.forest)
                } else { Text("滑动查看 · \(unit)") }
                Spacer()
                Text(labels.last ?? "")
            }.font(.caption2).foregroundStyle(.secondary)
        }
    }
}

struct SignIn: View {
    @EnvironmentObject var garage: Garage
    @State private var address = ""
    @State private var password = ""
    @State private var remember = true
    @FocusState private var focus: Bool

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 22) {
                VStack(alignment: .leading, spacing: 12) {
                    Emblem()
                    Text("行迹").font(.system(size: 40, weight: .bold, design: .rounded))
                    Text("TESLAMATE   /   DRIVE JOURNAL").font(.caption.weight(.bold)).tracking(2).foregroundStyle(Color.glow)
                }.padding(26).frame(maxWidth: .infinity, alignment: .leading)
                    .foregroundStyle(.white)
                    .background(Contours()).background(LinearGradient(colors: [.ink, Color(red: 0.02, green: 0.29, blue: 0.30)], startPoint: .topLeading, endPoint: .bottomTrailing))
                    .clipShape(RoundedRectangle(cornerRadius: 30))

                Panel {
                    Text("连接管理后台").font(.title3.bold())
                    Label("服务地址", systemImage: "globe").font(.caption).foregroundStyle(.secondary)
                    TextField("https://example.com/admin/", text: $address)
                        .keyboardType(.URL).textContentType(.URL).autocorrectionDisabled().textInputAutocapitalization(.never)
                    Divider()
                    Label("管理密码", systemImage: "key").font(.caption).foregroundStyle(.secondary)
                    SecureField("输入 ADMIN_PASSWORD", text: $password)
                        .textContentType(.password).focused($focus).onSubmit(connect)
                    Divider()
                    Toggle("记住密码并自动登录", isOn: $remember)
                    if let message = garage.error { Text(message).font(.footnote).foregroundStyle(.red) }
                    Button(action: connect) {
                        Group {
                            if garage.busy { ProgressView().tint(.white) }
                            else { Label("连接车辆", systemImage: "arrow.right") }
                        }.font(.headline).frame(maxWidth: .infinity, minHeight: 38)
                    }.buttonStyle(.borderedProminent).tint(Color(red: 0, green: 0.43, blue: 0.38))
                        .disabled(garage.busy || address.isEmpty || password.isEmpty)
                }
                Label("仅连接你自己的 HTTPS 服务。记住的密码保存在本机钥匙串中。", systemImage: "lock.shield")
                    .font(.footnote).foregroundStyle(.secondary)
                if garage.saved {
                    Button("清除已保存的密码", role: .destructive) { garage.erase(); password = "" }
                        .disabled(garage.busy)
                }
            }.frame(maxWidth: 540).padding(20).frame(maxWidth: .infinity)
        }.scrollDismissesKeyboard(.interactively)
            .background(Color.paper.ignoresSafeArea())
            .onAppear { address = garage.address }
    }
    private func connect() {
        guard !garage.busy, !address.isEmpty, !password.isEmpty else { return }
        focus = false
        let secret = password
        password = ""
        Task { await garage.signIn(address: address, password: secret, remember: remember) }
    }
}
