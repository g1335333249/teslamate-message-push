import SwiftUI
import AppIntents
import UserNotifications
import ActivityKit
import WidgetKit
import WatchConnectivity

struct StatusIntent:AppIntent {
    static var title:LocalizedStringResource="查询车况"
    static var authenticationPolicy: IntentAuthenticationPolicy = .requiresAuthentication
    func perform()async throws->some IntentResult & ProvidesDialog {
        let x=Status.saved
        let response=[x.state,x.battery,x.range,x.lock,x.detail,x.stamp].joined(separator:"，")
        return .result(dialog:"\(response)")
    }
}
struct MileShortcuts:AppShortcutsProvider {
    static var appShortcuts:[AppShortcut] {
        AppShortcut(intent:StatusIntent(),phrases:["用\(.applicationName)查车况","查看\(.applicationName)剩余电量"],shortTitle:"查询车况",systemImageName:"bolt.car")
    }
}

final class QuickScene:NSObject,UIWindowSceneDelegate {
    func scene(_ scene:UIScene,willConnectTo session:UISceneSession,options connectionOptions:UIScene.ConnectionOptions){
        if let shortcut=connectionOptions.shortcutItem{UserDefaults.standard.set(Int(shortcut.type) ?? 0,forKey:"tab")}
    }
    func windowScene(_ windowScene:UIWindowScene,performActionFor shortcutItem:UIApplicationShortcutItem,completionHandler:@escaping (Bool)->Void){
        UserDefaults.standard.set(Int(shortcutItem.type) ?? 0,forKey:"tab");completionHandler(true)
    }
}
@MainActor final class MileDelegate:NSObject,UIApplicationDelegate {
    func application(_ application:UIApplication,configurationForConnecting connectingSceneSession:UISceneSession,options:UIScene.ConnectionOptions)->UISceneConfiguration {
        let config=UISceneConfiguration(name:nil,sessionRole:connectingSceneSession.role)
        config.delegateClass=QuickScene.self;return config
    }
    func application(_ application:UIApplication,didRegisterForRemoteNotificationsWithDeviceToken deviceToken:Data){
        Bridge.shared.token=deviceToken.map{String(format:"%02x",$0)}.joined()
    }
    func application(_ application:UIApplication,didFailToRegisterForRemoteNotificationsWithError error:Error){
        Bridge.shared.error="无法注册 Apple 推送，请核对签名和权限。"
    }
}

@MainActor final class Bridge:NSObject,ObservableObject,WCSessionDelegate {
    static let shared=Bridge()
    @Published var token=""
    @Published var error=""
    var published=Date.distantPast
    var lastScope=""
    var registeredAt=Date.distantPast
    var retryAfter=Date.distantPast
    var latest:Data?
    var activity:Activity<DriveActivity>?
    var wantsActivity=false
    var bound=""
    var posting=false
    var hasPlus:Bool {
        #if MILE_PLUS
        return true
        #else
        return false
        #endif
    }
    func setup(){
        UIApplication.shared.shortcutItems=[("0","车况","car.fill"),("4","行程","map"),("2","账本","wallet.pass"),("1","数据","chart.bar")].map {
            UIApplicationShortcutItem(type:$0.0,localizedTitle:$0.1,localizedSubtitle:nil,icon:UIApplicationShortcutIcon(systemImageName:$0.2),userInfo:nil)
        }
        if hasPlus && WCSession.isSupported(){WCSession.default.delegate=self;WCSession.default.activate()}
        for existing in Activity<DriveActivity>.activities {Task{await existing.end(nil,dismissalPolicy:.immediate)}}
    }
    nonisolated func session(_ session:WCSession,activationDidCompleteWith state:WCSessionActivationState,error:Error?){
        Task{@MainActor in self.transfer()}
    }
    nonisolated func sessionDidBecomeInactive(_ session:WCSession){}
    nonisolated func sessionDidDeactivate(_ session:WCSession){session.activate()}
    func transfer(){
        if hasPlus,WCSession.isSupported(),WCSession.default.activationState == .activated,WCSession.default.isWatchAppInstalled,let latest{
            do{try WCSession.default.updateApplicationContext(["snapshot":latest])}
            catch{errorMessage("手表同步失败")}
        }
    }
    func errorMessage(_ text:String){error=text}
    func publish(_ state:Status){
        guard let data=try? JSONEncoder().encode(state),data != latest else{return}
        latest=data;Status.shared?.set(data,forKey:Status.key)
        if state == .empty || Date().timeIntervalSince(published)>300 || Status.empty.battery==state.battery {
            WidgetCenter.shared.reloadAllTimelines();published=Date()
        }
        transfer()
    }
    func clear(){
        bound="";publish(.empty);stop()
    }
    func stop(){
        wantsActivity=false
        if let current=activity{Task{await current.end(nil,dismissalPolicy:.immediate)}}
        activity=nil
    }
    func update(_ garage:Garage){
        guard let car=garage.car,let snapshot=garage.overview else{clear();return}
        let live=car.live
        let moving=car.state=="driving",charging=car.state=="charging"
        let active=snapshot.connected && !car.offline
        let text=charging ? digits(live?.power)+" kW · 已充 "+digits(live?.added)+" kWh":moving ? digits(car.speed,0)+" km/h · "+digits(live?.distance)+" km":""
        let value=Status(state:active ? car.status:"历史快照",battery:(car.battery.map(String.init) ?? "—")+"%",range:digits(car.range,0)+" km",lock:car.locked.map{$0 ? "已锁":"未锁"} ?? "锁未知",sentry:car.sentry.map{$0 ? "哨兵开":"哨兵关"} ?? "",detail:text,stamp:String(snapshot.now.timestamp.suffix(11))+" 同步")
        if lastScope != garage.scope {
            if !lastScope.isEmpty {stop()}
            published = .distantPast
            lastScope=garage.scope
        }
        if garage.local("share",false){publish(value)}else if latest != nil || Status.saved != .empty {publish(.empty)}
        if hasPlus,Date()>=retryAfter,garage.local("notifications",false),garage.enabled("applePush"),(bound != garage.scope+token || Date().timeIntervalSince(registeredAt)>86400),!posting {
            if token.isEmpty {UIApplication.shared.registerForRemoteNotifications()}
            else {Task{await register(garage,true)}}
        }
        if Date()>=retryAfter,!garage.local("notifications",false),!bound.isEmpty,!posting {Task{await register(garage,false)}}
        if let a=activity,a.attributes.mode != car.state || a.attributes.car != car.id {stop()}
        if wantsActivity && hasPlus && active && (moving || charging) {
            let content=ActivityContent(state:value,staleDate:Date().addingTimeInterval(90))
            if let a=activity{Task{await a.update(content)}}
            else {
                do{activity=try Activity.request(attributes:DriveActivity(car:car.id,mode:car.state),content:content,pushType:nil)}
                catch{errorMessage("启动实时活动失败，请检查系统权限。");stop()}
            }
        }
    }
    func register(_ garage:Garage,_ enable:Bool) async{
        guard let client=garage.client,!posting else{return}
        let key=garage.scope+token
        posting=true;defer{posting=false}
        retryAfter=Date().addingTimeInterval(60)
        do{
            let payload=try JSONSerialization.data(withJSONObject:["Token":token,"ID":installation(),"Enable":enable,"Car":garage.selected])
            _=try await client.data("apple",body:payload)
            bound=enable ? key:"";error="";registeredAt=Date();retryAfter = .distantPast
        }catch{errorMessage(error.localizedDescription)}
    }
    func installation()->String{
        if let value=UserDefaults.standard.string(forKey:"installation"){return value}
        let id=UUID().uuidString;UserDefaults.standard.set(id,forKey:"installation");return id
    }
}

struct AppleOptions:View {
    @EnvironmentObject var garage:Garage
    @ObservedObject var bridge=Bridge.shared
    @State var sharing=false
    @State var push=false
    @State var activity=false
    var body:some View{
        Form {
            Section {
                Toggle("允许同步车况快照",isOn:$sharing).onChange(of:sharing){_,value in
                    garage.store("share",value);bridge.update(garage)
                }
                Text("授权后可用 Siri 查询。增强版还可在桌面、锁屏和手表显示上次同步的电量、续航和锁车状态，不包含定位。").font(.caption)
            }
            Section("实时活动与灵动岛"){
                Toggle("显示本次充电或行程",isOn:$activity).disabled(!bridge.hasPlus || !["driving","charging"].contains(garage.car?.state ?? ""))
                    .onChange(of:activity){_,value in
                        if value {bridge.wantsActivity=true;bridge.update(garage)}else{bridge.stop()}
                    }
                Text("增强版可用。前台更新，后台显示最后一次同步时间。").font(.caption)
            }
            Section("车辆事件通知"){
                Toggle("Apple 推送",isOn:$push).disabled(!bridge.hasPlus || (!garage.enabled("applePush") && !push))
                    .onChange(of:push){_,v in
                        Task {
                            if v {
                                guard (try? await UNUserNotificationCenter.current().requestAuthorization(options:[.alert,.sound]))==true else{push=false;return}
                                garage.store("notifications",true)
                                UIApplication.shared.registerForRemoteNotifications()
                                bridge.update(garage)
                            } else {
                                garage.store("notifications",false)
                                await bridge.register(garage,false)
                            }
                        }
                    }
                Text("需要增强版签名和服务器 APNs 密钥。仅订阅选中的车辆。").font(.caption)
                if !bridge.bound.isEmpty{Text("已登记").foregroundStyle(Color.forest)}
            }
            if !bridge.error.isEmpty{Text(bridge.error).foregroundStyle(.orange)}
        }.navigationTitle("Apple 设备")
        .onAppear{sharing=garage.local("share",false);push=garage.local("notifications",false);activity=bridge.wantsActivity}
    }
}
