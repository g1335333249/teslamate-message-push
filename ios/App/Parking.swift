import SwiftUI
import MapKit
import PhotosUI
import UserNotifications
import CryptoKit

struct ParkingNote: Codable, Equatable {
    var spot="", free="", hourly="", cap=""
    var reminder:Date?
    func estimate(_ elapsed:TimeInterval) ->Double? {
        guard let rate=Double(hourly),rate>=0,rate<1e6, let minutes=Double(free.isEmpty ? "0":free),minutes>=0,minutes.isFinite else{return nil}
        let blocks=ceil(max(0,elapsed-minutes*60)/3600)
        if cap.isEmpty {return blocks*rate}
        guard let top=Double(cap),top>0,top.isFinite else{return nil}
        return min(top,blocks*rate)
    }
}

struct LocalPhoto:View {
    let key:String
    @EnvironmentObject var garage:Garage
    @State private var selection:PhotosPickerItem?
    @State private var image:UIImage?
    @State private var camera=false
    @State private var failed=false
    private var file:URL {
        let name=SHA256.hash(data:Data((garage.scope+"|"+key).utf8)).map{String(format:"%02x",$0)}.joined()
        return URL.applicationSupportDirectory.appending(path:"MilePhotos/"+name+".jpg")
    }
    private func save(_ source:UIImage) {
        let factor=min(1,1600/max(1,max(source.size.width,source.size.height)))
        let size=CGSize(width:source.size.width*factor,height:source.size.height*factor)
        let format=UIGraphicsImageRendererFormat();format.scale=1
        let resized=UIGraphicsImageRenderer(size:size,format:format).image{_ in source.draw(in:CGRect(origin:.zero,size:size))}
        do {
            var folder=file.deletingLastPathComponent()
            try FileManager.default.createDirectory(at:folder,withIntermediateDirectories:true)
            var values=URLResourceValues();values.isExcludedFromBackup=true
            try folder.setResourceValues(values)
            guard let data=resized.jpegData(compressionQuality:0.8) else{throw AccessError.invalidResponse}
            try data.write(to:file,options:[.atomic,.completeFileProtection])
            image=resized;failed=false
        } catch {failed=true}
    }
    var body:some View {
        VStack(alignment:.leading) {
            if let image { Image(uiImage:image).resizable().scaledToFit().clipShape(RoundedRectangle(cornerRadius:14)) }
            HStack {
                PhotosPicker(selection:$selection,matching:.images){Label("相册",systemImage:"photo")}
                if UIImagePickerController.isSourceTypeAvailable(.camera) {
                    Button("拍摄",systemImage:"camera"){camera=true}
                }
                Spacer()
                if image != nil {Button("移除",role:.destructive){
                    do {try FileManager.default.removeItem(at:file);self.image=nil} catch {failed=true}
                }}
            }.buttonStyle(.borderless)
            if failed {Text("照片处理失败，请重试").foregroundStyle(.orange)}
        }.task(id:file){ image=UIImage(contentsOfFile:file.path) }
        .task(id:selection){
            guard let selection else{return}
            defer{self.selection=nil}
            if let raw=try? await selection.loadTransferable(type:Data.self),let photo=UIImage(data:raw),!Task.isCancelled {save(photo)} else {failed=true}
        }.fullScreenCover(isPresented:$camera){CameraCapture{ photo in if let photo {save(photo)};camera=false }.ignoresSafeArea()}
    }
}

struct CameraCapture:UIViewControllerRepresentable {
    let finish:(UIImage?)->Void
    final class Delegate:NSObject,UINavigationControllerDelegate,UIImagePickerControllerDelegate {
        let finish:(UIImage?)->Void
        init(_ finish:@escaping (UIImage?)->Void){self.finish=finish}
        func imagePickerControllerDidCancel(_ picker:UIImagePickerController){finish(nil)}
        func imagePickerController(_ picker:UIImagePickerController,didFinishPickingMediaWithInfo info:[UIImagePickerController.InfoKey:Any]){
            finish(info[.originalImage] as? UIImage)
        }
    }
    func makeCoordinator()->Delegate{Delegate(finish)}
    func makeUIViewController(context:Context)->UIImagePickerController{
        let source=UIImagePickerController();source.sourceType = .camera; source.delegate=context.coordinator
        return source
    }
    func updateUIViewController(_ vc:UIImagePickerController,context:Context){}
}

@MainActor final class Walker:NSObject,ObservableObject,CLLocationManagerDelegate {
    private let manager=CLLocationManager()
    @Published var distance:String?
    var target:CLLocation?
    func locate(_ pair:[Double]) {
        target=CLLocation(latitude:pair[0],longitude:pair[1])
        manager.delegate=self
        if manager.authorizationStatus == .notDetermined {manager.requestWhenInUseAuthorization()}
        else {request()}
    }
    func request(){
        if [.authorizedWhenInUse,.authorizedAlways].contains(manager.authorizationStatus){manager.requestLocation()}
        else {distance="未获得定位权限"}
    }
    nonisolated func locationManagerDidChangeAuthorization(_ manager:CLLocationManager){
        Task { @MainActor in
            if self.manager.authorizationStatus != .notDetermined && self.target != nil {self.request()}
        }
    }
    nonisolated func locationManager(_ manager:CLLocationManager,didFailWithError error:Error){
        Task { @MainActor in self.distance="暂时无法定位" }
    }
    nonisolated func locationManager(_ manager:CLLocationManager,didUpdateLocations locations:[CLLocation]){
        guard let here=locations.last else{return}
        Task { @MainActor in
            if let target=self.target {self.distance="直线距离约 \(digits(here.distance(from:target),0)) 米"}
        }
    }
}

struct ParkingDesk:View {
    @EnvironmentObject var garage:Garage
    @AppStorage(MapCoordinates.preference) private var correct=MapCoordinates.defaultCorrection
    @StateObject private var walker=Walker()
    var body: some View {
        List {
            let live=garage.car?.live
            if !garage.enabled("privacy"),let pair=live?.fix, let p=MapCoordinates(correct:correct).point(pair) {
                Section("车辆最后上报") {
                    Map(initialPosition:.region(MKCoordinateRegion(center:p,latitudinalMeters:380,longitudinalMeters:380))){
                        Marker("车辆",coordinate:p)
                    }.id(pair).frame(height:210)
                    Text((live?.place ?? "")+" · "+(live?.fixAt?.timestamp ?? "时间未知")).font(.caption)
                    Button(walker.distance ?? "测量我与车辆的直线距离"){walker.locate(pair)}
                    if garage.enabled("navigate") {
                        Button("苹果地图步行导航"){
                            let item=MKMapItem(placemark:MKPlacemark(coordinate:p));item.name="车辆"
                            item.openInMaps(launchOptions:[MKLaunchOptionsDirectionsModeKey:MKLaunchOptionsDirectionsModeWalking])
                        }
                        if let g=MapCoordinates(correct:true).point(pair),let url=URL(string:"https://uri.amap.com/navigation?to=\(g.longitude),\(g.latitude)&mode=walk&coordinate=gaode&callnative=1"){
                            Link("高德地图步行导航",destination:url)
                        }
                    }
                }
            } else { Text("暂无可显示的定位") }
            if garage.enabled("parkingAid"), garage.car?.state != "driving",let start=live?.since?.instant {
                ParkingForm(start:start).id(start)
            }
            if garage.enabled("parkingAid") {
                let previous:[Date]=garage.local("parkedSessions",[])
                if !previous.isEmpty {
                    Section("本机停车记录"){
                        ForEach(previous,id:\.self){date in
                            let key="parking-\(Int(date.timeIntervalSince1970))"
                            let info=garage.local(key,ParkingNote())
                            DisclosureGroup(date.formatted()+" "+info.spot) {LocalPhoto(key:key)}
                        }
                    }
                }
            }
            if garage.enabled("parkingTimeline"){NavigationLink("停车历史与耗电"){AnalysisScreen(view:.parkingTimeline)}}
        }.navigationTitle("停车助手")
    }
}

struct ParkingForm:View {
    let start:Date
    @EnvironmentObject var garage:Garage
    @State private var note=ParkingNote()
    @State private var message=""
    @State private var editing:Expense?
    private var key:String {"parking-\(Int(start.timeIntervalSince1970))"}
    var body:some View {
        Section("本次停车 · "+start.formatted(date:.abbreviated,time:.shortened)){
            TextField("楼层、区域、车位号",text:$note.spot)
            LocalPhoto(key:key)
        }
        Section("计费估算 · 超时按整小时计"){
            TextField("免费分钟",text:$note.free).keyboardType(.numberPad)
            TextField("每小时费用",text:$note.hourly).keyboardType(.decimalPad)
            TextField("单次封顶金额（可选）",text:$note.cap).keyboardType(.decimalPad)
            TimelineView(.periodic(from:.now,by:30)){context in
                if let value=note.estimate(context.date.timeIntervalSince(start)){
                    LabeledContent("预计费用",value:"¥"+digits(value,2))
                    if garage.enabled("ledger"){
                        Button("核对后记入账本"){editing=Expense(Day:garage.today,Category:"停车",Amount:value)}
                    }
                }
            }
            Button("免费结束前 5 分钟提醒"){Task{await schedule()}}
            if let reminder=note.reminder {
                Button("取消提醒 · "+reminder.formatted()){
                    UNUserNotificationCenter.current().removePendingNotificationRequests(withIdentifiers:[garage.scope+key]);note.reminder=nil
                }
            }
            if !message.isEmpty {Text(message).font(.caption)}
        }.onAppear{note=garage.local(key,ParkingNote())
            var dates:[Date]=garage.local("parkedSessions",[])
            if !dates.contains(start){dates.insert(start,at:0);garage.store("parkedSessions",dates)}
        }
        .onChange(of:note){_,value in garage.store(key,value)}
        .sheet(item:$editing){ item in RecordExpense(entry:item).privacyShield() }
    }
    func schedule() async {
        guard let minutes=Double(note.free),minutes>5,minutes<10080 else{message="免费时间应大于 5 分钟且少于一周";return}
        let fire=start.addingTimeInterval(60*(minutes-5))
        let center=UNUserNotificationCenter.current()
        do {
            guard try await center.requestAuthorization(options:[.alert,.sound]),fire>Date() else {message="提醒时间已过或通知未授权";return}
            let content=UNMutableNotificationContent();content.title="停车提醒";content.body="预计还有 5 分钟结束免费停车";content.sound = .default
            try await center.add(UNNotificationRequest(identifier:garage.scope+key,content:content,trigger:UNTimeIntervalNotificationTrigger(timeInterval:max(1,fire.timeIntervalSinceNow),repeats:false)))
            note.reminder=fire;message="已安排本机提醒，提前离开请取消"
        }catch{message="提醒设置失败"}
    }
}
