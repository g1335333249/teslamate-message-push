import SwiftUI

struct Management: View {
    @EnvironmentObject var garage: Garage
    @State private var exiting = false
    @State private var lockError = false
    var body: some View {
        AdaptiveList {
            Section {
                HStack(spacing: 14) {
                    Emblem()
                    VStack(alignment: .leading, spacing: 5) {
                        Text(garage.client?.base.host ?? "行迹").font(.headline)
                        Text(garage.overview?.connected == true ? "采集已连接" : "采集已断开")
                            .foregroundStyle(.secondary).font(.footnote)
                    }
                }
            }
            Section("我的行迹") {
                NavigationLink { VehicleCare() } label: { MenuLine(title:"车辆档案与养护",icon:"car.fill") }
                NavigationLink { Personal() } label: { MenuLine(title:"外观与布局",icon:"paintpalette.fill") }
                if garage.enabled("personalSync") && garage.selected>0 {
                    NavigationLink { DeviceSync() } label:{MenuLine(title:"设备同步",icon:"arrow.triangle.2.circlepath.icloud")}
                }
                NavigationLink { AppleOptions() } label: { MenuLine(title:"小组件与通知",icon:"bell.fill") }
            }
        } trailing: {
            Section("管理后台") {
                NavigationLink { PreferencesView() } label: { MenuLine(title: "功能设置", icon: "switch.2") }
                NavigationLink { QueryLibrary() } label: { MenuLine(title: "卡片预览", icon: "rectangle.stack.fill", color: .blue) }
                NavigationLink { DeliveryLog() } label: { MenuLine(title: "投递日志", icon: "paperplane.fill", color: .indigo) }
                NavigationLink { LinkManager() } label: { MenuLine(title: "分享管理", icon: "link", color: .orange) }
                NavigationLink { SystemView() } label: { MenuLine(title: "运行监控", icon: "waveform.path.ecg") }
            }
            Section("设备与登录") {
                Toggle("打开时验证设备身份", isOn: Binding(get: { garage.requiresUnlock }, set: { flag in
                    Task {
                        await garage.setLock(flag)
                        lockError = flag && !garage.requiresUnlock
                    }
                }))
                if lockError { Text("未完成设备验证，解锁保护未开启。").foregroundStyle(.orange).font(.caption) }
                LabeledContent("自动登录", value: garage.saved ? "已开启" : "已关闭")
                Text("可使用 Face ID、触控 ID 或设备密码解锁。退出后可重新选择是否记住密码。")
                    .font(.footnote).foregroundStyle(.secondary)
            }
            Section {
                Button("退出并清除密码", role: .destructive) { exiting = true }
            } footer: { Text("行迹  ·  \(Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "1.0")") }
        }.navigationTitle("我的")
        .confirmationDialog("退出当前服务？", isPresented: $exiting) {
            Button("退出并清除密码", role: .destructive) { garage.signOut() }
        }
    }
}

struct PreferencesView: View {
    @EnvironmentObject var garage: Garage
    @Environment(\.dismiss) var dismiss
    @State private var schema: SettingsResult?
    @State private var draft = Preferences(Revision: 0, Flags: [:], Values: [:])
    @State private var search = ""
    @State private var status: String?
    @State private var success = false
    @State private var discard = false
    @State private var reload = false
    @State private var busy = false

    private var changed: Bool { schema != nil && draft != schema?.settings }

    var body: some View {
        List {
            if let schema {
                Section {
                    HStack {
                        Metric(label: "已开启", value: String(draft.Flags.values.filter { $0 }.count), unit: "/ \(draft.Flags.count)")
                        Metric(label: "设置版本", value: String(draft.Revision))
                    }
                    Text([schema.database ? "数据库已配置" : "未配置数据库",
                          schema.maps ? "地图已配置" : "地图未配置", schema.chats ? "已配置指令群" : "未配置指令群"].joined(separator: " · "))
                        .font(.caption).foregroundStyle(.secondary)
                }
                ForEach(schema.groups, id: \.self) { group in
                    let fields = schema.fields.filter { field in
                        field.Group == group && (search.isEmpty || (group + field.Label + field.Key).localizedCaseInsensitiveContains(search))
                    }
                    if !fields.isEmpty {
                        Section {
                            if search.isEmpty {
                                DisclosureGroup {
                                    editor(fields)
                                } label: {
                                    LabeledContent(group, value: "\(fields.filter { draft.Flags[$0.Key] == true }.count) 项开启")
                                }
                            } else { editor(fields) }
                        } header: { if !search.isEmpty { Text(group) } }
                    }
                }
            } else if busy { ProgressView() }
        }
        .searchable(text: $search, prompt: "搜索功能、阈值或原配置名")
        .navigationTitle("功能设置")
        .navigationBarBackButtonHidden(changed)
        .toolbar {
            if changed {
                ToolbarItem(placement: .topBarLeading) { Button("取消") { discard = true } }
            }
            ToolbarItem(placement: .topBarTrailing) {
                Button("重新读取", systemImage: "arrow.clockwise") {
                    if changed { reload = true } else { Task { await sync(false) } }
                }
            }
        }
        .safeAreaInset(edge: .bottom) {
            VStack(alignment: .leading, spacing: 8) {
                if let status { Text(status).font(.footnote).foregroundStyle(success ? Color.forest : .orange) }
                Button { Task { await sync(true) } } label: {
                    Text(busy ? "处理中…" : changed ? "保存并生效" : "暂无修改").bold().frame(maxWidth: .infinity, minHeight: 34)
                }.buttonStyle(.borderedProminent).disabled(!changed)
            }.padding().background(.bar)
        }.disabled(busy)
        .confirmationDialog("放弃尚未保存的修改？", isPresented: $discard) {
            Button("放弃并离开", role: .destructive) { dismiss() }
        }
        .confirmationDialog("重新读取会丢弃本地修改", isPresented: $reload) {
            Button("读取服务器设置", role: .destructive) { Task { await sync(false) } }
        }
        .task { if schema == nil { await sync(false) } }
    }

    private func editor(_ fields: [SettingsResult.Field]) -> some View {
        ForEach(fields) { f in
            if f.Switch {
                Toggle(isOn: Binding(get: { draft.Flags[f.Key] ?? false }, set: { draft.Flags[f.Key] = $0; status = nil })) {
                    VStack(alignment: .leading) {
                        Text(f.Label)
                        if f.Group == "车辆提醒" { Text(f.Key).font(.caption2).foregroundStyle(.secondary) }
                    }
                }
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    Text(f.Label).font(.subheadline)
                    TextField(f.Default.isEmpty ? "可选" : f.Default,
                              text: Binding(get: { draft.Values[f.Key] ?? "" }, set: { draft.Values[f.Key] = $0; status = nil }),
                              axis: .vertical)
                        .lineLimit(1...10).textFieldStyle(.roundedBorder)
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                }
            }
        }
    }

    private func sync(_ write: Bool) async {
        guard let service = garage.client, !busy else { return }
        busy = true
        defer { busy = false }
        do {
            let body = write ? try JSONEncoder().encode(draft) : nil
            let result: SettingsResult = try await service.read("settings", body: body)
            schema = result
            draft = result.settings
            status = write ? "已保存 · 设置版本 \(draft.Revision)" : nil
            success = true
            if write { await garage.refresh() }
        } catch {
            success = false
            status = error.localizedDescription
        }
    }
}

struct DeliveryLog: View {
    @EnvironmentObject var garage: Garage
    @State private var filter = "全部"
    @State private var retry: UInt64?
    @State private var refresh = 0
    @State private var error: String?
    var body: some View {
        Remote(key: String(refresh)) { service -> [Delivery] in
            let list: [Delivery]? = try await service.read("records")
            return list ?? []
        } content: { rows in
            List {
                Picker("筛选", selection: $filter) {
                    ForEach(["全部","重试中","已过期","已发送"], id: \.self) { Text($0) }
                }.pickerStyle(.segmented)
                if let error { Text(error).foregroundStyle(.orange) }
                let matches = rows.filter { filter == "全部" || filter == $0.Status }
                if matches.isEmpty { EmptyState() }
                ForEach(matches, id: \.ID) { row in
                    VStack(alignment: .leading, spacing: 6) {
                        LabeledContent(row.Kind, value: row.Status)
                        Text("#\(row.Car) · \(row.At.timestamp) · 失败 \(row.Failures) 次")
                            .font(.caption).foregroundStyle(.secondary)
                        if !row.Error.isEmpty { Text(row.Error).font(.footnote).foregroundStyle(.orange) }
                        if row.Status == "重试中" { Text("下次重试 \(row.Retry.timestamp)").font(.caption) }
                        if ["重试中","已过期"].contains(row.Status) {
                            Button("立即重试") { retry = row.ID }.buttonStyle(.bordered)
                        }
                    }
                }
            }.refreshable { refresh += 1 }
        }
        .navigationTitle("投递日志")
        .confirmationDialog("重新向飞书发送这条通知？", isPresented: Binding(get: { retry != nil }, set: { if !$0 { retry = nil } }), presenting: retry) { id in
            Button("确认重发") {
                Task {
                    do {
                        _ = try await garage.client?.data("retry", body: JSONEncoder().encode(["ID":id]))
                        error = nil
                        refresh += 1
                    } catch { self.error = error.localizedDescription }
                }
            }
        }
    }
}

struct LinkManager: View {
    @EnvironmentObject var garage: Garage
    @State private var revoking: String?
    @State private var refresh = 0
    @State private var error: String?
    var body: some View {
        Remote(key: String(refresh)) { client -> [SharedLink] in
            try await client.read("links")
        } content: { links in
            List {
                if let error { Text(error).foregroundStyle(.orange) }
                if links.isEmpty { EmptyState(text: "没有有效的地图分享") }
                ForEach(links, id: \.Token) { link in
                    VStack(alignment: .leading, spacing: 6) {
                        LabeledContent(link.Live ? "实时地图" : "历史地图", value: String(link.Token.suffix(10)))
                        Text("有效期至 \(link.Expires)").font(.caption).foregroundStyle(.secondary)
                    }.swipeActions {
                        Button("撤销", role: .destructive) { revoking = link.Token }
                    }
                }
                Text("向左滑动撤销链接，已下载的内容不受影响。").font(.footnote).foregroundStyle(.secondary)
            }.refreshable { refresh += 1 }
        }.navigationTitle("分享管理")
        .confirmationDialog("撤销后该链接将立即失效", isPresented: Binding(get: { revoking != nil }, set: { if !$0 { revoking = nil } }), presenting: revoking) { token in
            Button("确认撤销", role: .destructive) {
                Task {
                    do {
                        _ = try await garage.client?.data("links", body: JSONEncoder().encode(["Token":token]))
                        error = nil
                        refresh += 1
                    } catch { self.error = error.localizedDescription }
                }
            }
        }
    }
}

struct SystemView: View {
    @EnvironmentObject var garage: Garage
    @State private var refresh = 0
    var body: some View {
        Remote(key: String(refresh)) { service -> Diagnostics in
            try await service.read("system")
        } content: { info in
            List {
                Section("服务状态") {
                    LabeledContent("当前版本", value: String(info.version.prefix(10)))
                    LabeledContent("运行时间", value: "\(info.minutes) 分钟")
                    if let count = info.requests { LabeledContent("高德请求 / 失败", value: "\(count) / \(info.failures ?? 0)") }
                    if let count = info.count {
                        LabeledContent("数据库采样", value: "\(count) 次")
                        LabeledContent("平均耗时", value: digits(info.avg) + " ms")
                        LabeledContent("超过一秒", value: "\(info.slow ?? 0) 次")
                    }
                    NavigationLink("查服务") { QueryView(name: "查服务") }
                    NavigationLink("查配置") { QueryView(name: "查配置") }
                }
                if let log = info.audit {
                    Section("管理记录") {
                        ForEach(log.indices, id: \.self) { i in
                            VStack(alignment: .leading) {
                                Text(log[i].Action)
                                Text("\(log[i].At.timestamp) · \(log[i].Source)").font(.caption).foregroundStyle(.secondary)
                            }
                        }
                        if garage.enabled("csv") {
                            CSVShare(title: "管理记录", rows: [["时间","操作","来源网段"]] + log.map { [$0.At, $0.Action, $0.Source] })
                        }
                    }
                }
            }.refreshable { refresh += 1 }
        }.navigationTitle("运行监控")
    }
}
