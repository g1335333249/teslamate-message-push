import SwiftUI
import SafariServices

struct QueryView: View {
    @EnvironmentObject var garage: Garage
    let name: String
    var day: String? = nil
    @State private var date = Date()
    @State private var page = 1
    @State private var refresh = 0
    @State private var initialized = false

    private var parameters: [String:String] {
        var query = ["name":name, "day":Period.formatter().string(from: date), "page":String(page)]
        if garage.selected > 0 { query["car"] = String(garage.selected) }
        return query
    }
    var body: some View {
        ScrollView {
            VStack(spacing: 15) {
                if name == "查行程" || name == "查历史" {
                    HStack {
                        DatePicker("日期", selection: $date, displayedComponents: .date)
                            .labelsHidden().environment(\.locale, Locale(identifier: "zh_CN"))
                            .onChange(of: date) { _, _ in page = 1 }
                        Spacer()
                        if name == "查行程" {
                            Stepper("第 \(page) 页", value: $page, in: 1...9999).fixedSize()
                        }
                    }
                }
                if initialized {
                    let query = parameters
                    Remote(key: "\(garage.selected)-\(date)-\(page)-\(refresh)") { service -> Card in
                        try await service.read("card", query)
                    } content: { card in
                        CardBody(card: card)
                    }
                }
            }.frame(maxWidth: 680).padding().frame(maxWidth: .infinity)
        }
        .navigationTitle(name).navigationBarTitleDisplayMode(.inline)
        .toolbar { CarPicker() }
        .background(Color.paper.ignoresSafeArea())
        .refreshable { refresh += 1 }
        .onAppear {
            guard !initialized else { return }
            date = Period.formatter().date(from: day ?? garage.today) ?? Date()
            initialized = true
        }
    }
}

struct BrowserLink: Identifiable {
    let url: URL
    var id: String { url.absoluteString }
    init?(_ value: String?) {
        guard let value, let url = URL(string: value),
              url.scheme?.lowercased() == "https", url.host != nil, url.user == nil, url.password == nil else { return nil }
        self.url = url
    }
}

struct TripBrowser: UIViewControllerRepresentable {
    let url: URL
    func makeUIViewController(context: Context) -> SFSafariViewController {
        SFSafariViewController(url: url)
    }
    func updateUIViewController(_ controller: SFSafariViewController, context: Context) {}
}

struct CardBody: View {
    let card: Card
    @State private var selected: BrowserLink?
    var color: Color {
        switch card.header.template {
        case "red", "orange": return .orange
        case "blue": return .blue
        default: return .forest
        }
    }
    var body: some View {
        Panel {
            Text(card.header.title.content).font(.headline).foregroundStyle(color)
            ForEach(Array((card.elements ?? []).enumerated()), id: \.offset) { _, item in
                switch item.tag {
                case "hr": Divider()
                case "column_set":
                    LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], alignment: .leading, spacing: 9) {
                        ForEach(Array((item.columns ?? []).enumerated()), id: \.offset) { _, column in
                            VStack(alignment: .leading, spacing: 3) {
                                ForEach(Array(column.elements.enumerated()), id: \.offset) { _, field in
                                    CardLabel(item: field)
                                }
                            }.padding(12).frame(maxWidth: .infinity, alignment: .leading)
                            .background(color.opacity(0.075), in: RoundedRectangle(cornerRadius: 14))
                        }
                    }
                case "action":
                    ForEach(Array((item.actions ?? []).enumerated()), id: \.offset) { _, action in
                        if let link = BrowserLink(action.url) {
                            Button { selected = link } label: {
                                Label(action.text?.content ?? "打开地图", systemImage: "map")
                                    .frame(maxWidth: .infinity)
                            }.buttonStyle(.bordered)
                        }
                    }
                default: CardLabel(item: item)
                }
            }
        }
        .textSelection(.enabled)
        .sheet(item: $selected) { link in TripBrowser(url: link.url).ignoresSafeArea().privacyShield() }
    }
}

struct CardLabel: View {
    let item: Card.Element
    var body: some View {
        switch item.tag {
        case "markdown":
            let text = (item.content ?? "").replacingOccurrences(of: "</?font[^>]*>", with: "", options: .regularExpression)
            ForEach(Array(text.components(separatedBy: "\n").enumerated()), id: \.offset) { _, line in
                let strong = line.contains("**")
                Text(line.replacingOccurrences(of: "**", with: ""))
                    .font(strong ? .system(.headline, design: .rounded) : .subheadline)
                    .foregroundStyle(strong ? Color.primary : Color.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
        case "note":
            Text((item.elements ?? []).map(\.content).joined(separator: " "))
                .font(.footnote).foregroundStyle(.secondary)
        default:
            Text(item.text?.content ?? item.alt?.content ?? "").font(.subheadline.weight(.medium))
        }
    }
}

struct QueryLibrary: View {
    @EnvironmentObject var garage: Garage
    @State private var search = ""
    var body: some View {
        List {
            Section("示例卡片 · 不发送消息") {
                rows(["样例 · 行程结束", "样例 · 用车总结", "样例 · 停车掉电"])
            }
            Section("当前车辆") { rows(garage.overview?.commands ?? []) }
        }.navigationTitle("卡片预览").searchable(text: $search, prompt: "查找指令")
    }
    private func rows(_ names: [String]) -> some View {
        ForEach(names.filter { search.isEmpty || $0.contains(search) }, id: \.self) { name in
            NavigationLink(name) { QueryView(name: name) }
        }
    }
}
