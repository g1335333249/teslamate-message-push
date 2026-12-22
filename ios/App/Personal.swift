import SwiftUI

struct VehicleProfile: Codable, Equatable {
    var model = "Model Y L"
    var color = 0
    var wheels = ""
    var delivery = ""
    var capacity = ""
    var price = ""
    var company = ""
    var finish: VehicleFinish { VehicleFinish(rawValue: color) ?? .pearl }
}

extension Garage {
    var scope: String { address + "/" + String(selected) }
    var profile: VehicleProfile { local("profile",VehicleProfile()) }
    func local<T:Codable>(_ name:String,_ fallback:T)->T {
        guard let data = UserDefaults.standard.data(forKey:scope+name) else {return fallback}
        return (try? JSONDecoder().decode(T.self,from:data)) ?? fallback
    }
    func store<T:Codable>(_ name:String,_ value:T) {
        objectWillChange.send()
        UserDefaults.standard.set(try? JSONEncoder().encode(value),forKey:scope+name)
    }
}

struct Personal: View {
    @AppStorage(MapCoordinates.preference) private var correctMap = MapCoordinates.defaultCorrection
    @AppStorage("quickOrder") var shortcuts = QuickActions.order
    @AppStorage("appearance") var theme = 0
    @AppStorage("panels") var order = "车况,趋势,总结"
    @AppStorage("hiddenPanels") var hidden = ""
    var body: some View {
        List {
            Picker("外观",selection:$theme) {
                Text("跟随系统").tag(0);Text("浅色").tag(1);Text("深色").tag(2)
            }
            Section {
                Toggle("中国大陆地图纠偏", isOn: $correctMap)
            } footer: {
                Text("在大陆底图上对齐行驶轨迹和停车位置。若数据源已做过纠偏，或使用海外底图，请关闭。原始定位和轨迹导出不受影响。")
            }
            Section("快捷操作 · 拖动排序") {
                ForEach(shortcuts.components(separatedBy:","),id:\.self) { Text($0) }
                    .onMove { source,target in
                        var items = shortcuts.components(separatedBy:",")
                        items.move(fromOffsets:source,toOffset:target)
                        shortcuts = items.joined(separator:",")
                    }
            }
            Section("首页卡片 · 长按右侧拖动") {
                ForEach(order.components(separatedBy:","),id:\.self) { item in
                    Toggle(item,isOn:Binding(get:{ !hidden.contains(item) },set:{ on in
                        hidden = on ? hidden.replacingOccurrences(of:item,with:"") : hidden+item
                    }))
                }.onMove { offsets,dest in
                    var names=order.components(separatedBy:",")
                    names.move(fromOffsets:offsets,toOffset:dest)
                    order=names.joined(separator:",")
                }
            }
        }.navigationTitle("外观与布局").environment(\.editMode,.constant(.active))
    }
}

struct OfflineSnapshot: View {
    let cache: Overview
    let retry: () -> Void
    @EnvironmentObject var garage: Garage
    var body: some View {
        ScrollView {
            VStack(spacing:16) {
                Label("离线快照 · "+cache.now.timestamp,systemImage:"wifi.slash")
                ForEach(cache.cars) { car in
                    Panel {
                        Text(car.name).font(.headline)
                        BluetoothEntry(name: car.name, scope: garage.address + "/" + String(car.id))
                        HStack {
                            Metric(label:"电量",value:car.battery.map(String.init) ?? "—",unit:"%")
                            Metric(label:"续航",value:digits(car.range),unit:"km")
                            Metric(label:"里程",value:digits(car.km),unit:"km")
                        }
                    }
                }
                Button("重新连接",action:retry).disabled(garage.busy)
                Button("返回登录"){garage.offline=nil}
            }.padding()
        }.background(Color.paper)
    }
}
