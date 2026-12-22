import SwiftUI
import MapKit
import Charts

struct JourneyPage: Decodable {
    let rows:[Journey]
    let total:Int
    let days:[String:DaySummary]?
    let deferred:Bool?
}

struct Journey: Decodable {
    struct Level: Decodable {
        let label,color:String
        var tint:Color {
            let n=Int(color.dropFirst(),radix:16) ?? 0x73808b
            return Color(red:Double(n >> 16)/255,green:Double(n >> 8 & 255)/255,blue:Double(n & 255)/255)
        }
    }
    struct Mean: Decodable {
        let Count:Int
        let Minutes, Speed:Double
        let Energy,Efficiency,Achievement:Double?
    }
    let Mean:Mean?
    let ID:Int
    let Start,End,From,To,Comparison:String
    let KM,Minutes:Double
    let Energy,Achievement,Peak,Recovered,Idle,Price:Double?
    let Before,After:Int?
    let Points:[Sample]?
    let Levels:[Level]?
    let Spans:[[Int64]]?
    var efficiency:Double? { KM>0 ? Energy.map {1000*$0/KM}:nil }
    var originLabel: String { From.isEmpty ? "起点地址暂不可用" : From }
    var destinationLabel: String { To.isEmpty ? "终点地址暂不可用" : To }
    var title:String { originLabel + " → " + destinationLabel }
}

struct Journal: View {
    @EnvironmentObject var garage:Garage
    @State private var search=""
    @FocusState private var searching:Bool
    @State private var filter="全部"
    @State private var refresh=0
    private var stars:Set<Int> {garage.local("stars",Set<Int>())}
    private var query:[String:String] {
        var q=garage.period.query(garage.selected)
        let book:TripBook=garage.local("book",TripBook())
        q["search"]=search;q["filter"]=filter
        if !search.isEmpty {
            q["matches"]=book.notes.filter{$0.value.localizedCaseInsensitiveContains(search)}.keys.sorted().map(String.init).joined(separator:",")
            if !garage.enabled("privacy"),let alias=book.aliases.first(where:{$0.value==search}) { q["search"]=alias.key }
        }
        if filter=="收藏" { q["stars"]=stars.sorted().map(String.init).joined(separator:",") }
        return q
    }
    private var pageView:some View {
        let params = query
        return DriveFeed(params:params).id(params.descriptionForKey+String(refresh)+String(garage.enabled("privacy"))+String(garage.enabled("maps")))
    }
    var body:some View {
        ScrollView {
            VStack(spacing:16) {
                HStack(spacing: 10) {
                    Image(systemName:"magnifyingglass").foregroundStyle(.secondary)
                    TextField("地点、备注或日期", text:$search)
                        .focused($searching).submitLabel(.search)
                        .autocorrectionDisabled().onSubmit { searching=false }
                    if !search.isEmpty {
                        Button { search="" } label: { Image(systemName:"xmark.circle.fill").foregroundStyle(.secondary) }
                            .accessibilityLabel("清空搜索")
                    }
                    if searching { Button("完成"){searching=false} }
                }
                .padding(.horizontal,14).frame(minHeight:46)
                .background(Color.panel,in:RoundedRectangle(cornerRadius:15))
                HStack {
                    NavigationLink("实时行程"){ QueryView(name:"实时行程") }
                    Spacer()
                    NavigationLink("足迹与导出"){ Footprints() }
                }.buttonStyle(.bordered)
                if !garage.enabled("mobile") {
                    NavigationLink("查看最近行程"){ QueryView(name:"最近行程") }
                    Text("更新服务并开启「行迹动态车况与行程详情」后可查看原生时间轴。")
                } else {
                    PeriodBar()
                    Picker("筛选",selection:$filter) {
                        ForEach(["全部","收藏","远途","高能耗"],id:\.self){Text($0)}
                    }.pickerStyle(.segmented)
                    if filter=="远途" || filter=="高能耗" { Text(filter=="远途" ? "50 km 及以上":"200 Wh/km 及以上").font(.caption) }
                    if garage.period.valid && garage.selected>0 {
                        pageView
                    }
                }
            }.padding().frame(maxWidth:760).frame(maxWidth:.infinity)
        }.background(Color.paper).navigationTitle("行程").toolbar { CarPicker() }
            .scrollDismissesKeyboard(.interactively)
            .refreshable{refresh+=1}
    }
}

extension Dictionary where Key==String,Value==String {
    var descriptionForKey:String {keys.sorted().map { $0+"="+(self[$0] ?? "") }.joined(separator:"&")}
}

struct JourneyCard: View {
    @EnvironmentObject private var garage: Garage
    let trip:Journey
    let starred:Bool
    var preview = true
    var body:some View {
        Panel {
            HStack {
                Text(String(trip.Start.prefix(10))).font(.caption.bold()).foregroundStyle(.secondary)
                Spacer()
                if starred {Image(systemName:"star.fill").foregroundStyle(.orange)}
                Text("\(digits(trip.KM,2)) km").font(.headline).foregroundStyle(Color.forest)
                Image(systemName:"chevron.right").font(.caption)
            }
            VStack(alignment:.leading,spacing:8) {
                stopRow(trip.Start, trip.originLabel, icon: "circle.fill", color: .green)
                Text("┊   \(digits(trip.Minutes,0)) 分钟 · \(trip.Before.map(String.init) ?? "—")% → \(trip.After.map(String.init) ?? "—")%").foregroundStyle(.secondary).font(.caption)
                stopRow(trip.End, trip.destinationLabel, icon: "mappin.circle.fill", color: .orange)
            }.font(.subheadline.bold()).monospacedDigit()
            if let note=garage.local("book",TripBook()).notes[trip.ID] {Text(note).font(.footnote).foregroundStyle(.secondary)}
            if preview,let points=trip.Points,points.count>1 {
                RoutePreview(points:points,cursor:points.count-1).frame(height:126).clipShape(RoundedRectangle(cornerRadius:14)).allowsHitTesting(false)
            }
            HStack {
                Metric(label:"净耗电",value:digits(trip.Energy,2),unit:"kWh")
                Metric(label:"能耗",value:digits(trip.efficiency,0),unit:"Wh/km")
                Metric(label:"续航达成率",value:digits(trip.Achievement,2),unit:"%")
            }
        }
    }

    private func stopRow(_ time: String, _ place: String, icon: String, color: Color) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Image(systemName: icon).foregroundStyle(color).frame(width: 16)
            Text(String(time.suffix(5))).fixedSize()
            Text(garage.enabled("privacy") ? "已隐藏地点" : garage.local("book",TripBook()).label(place))
                .multilineTextAlignment(.leading).fixedSize(horizontal: false, vertical: true)
        }
    }
}

struct RoutePreview:View {
    @AppStorage(MapCoordinates.preference) private var correctMap = MapCoordinates.defaultCorrection
    let points:[Sample]
    let cursor:Int
    var levels:[Journey.Level]=[]
    var spans:[[Int64]]=[]
    var interactive=false
    var plan:RoutePlan?=nil
    var layer=0
    var paint=0
    var select: ((Int)->Void)?
    private var style: MapStyle {
        if layer==1 {return .imagery(elevation:.flat)}
        if layer==2 {return .hybrid(elevation:.flat)}
        return .standard(elevation:.flat)
    }
    private func stroke(_ band:Int)->Color {
        if band<0 {return .teal}
        if paint==0 {return levels.indices.contains(band) ? levels[band].tint : .teal}
        return [Color.green,.mint,.blue,.orange,.red][band]
    }
    private func category(_ point:Sample)->Int {
        let value:Double?
        switch paint {
        case 1: value=point.s.map{$0/30}
        case 2: value=point.a.map{$0/100}
        default: value=point.w.map{max(0,$0/15+1)}
        }
        return value.map{Int(max(0,min(4,$0)))} ?? -1
    }
    private var stops:[Int] {
        guard interactive else{return []}
        var start:Int?
        var markers:[Int]=[]
        for (i,p) in points.enumerated() {
            if p.gap==true || (p.s ?? 2)>=1 {start=nil}
            if (p.s ?? 2)<1 {
                if start==nil {start=i}
                if let j=start,p.t-points[j].t>=120000,markers.last != j {markers.append(j)}
            }
        }
        return markers
    }
    struct Line:Identifiable {
        let id:Int
        let band:Int
        var path:[CLLocationCoordinate2D]
    }
    func lines(_ coordinates: [CLLocationCoordinate2D?]) -> [Line] {
        var result = [Line]()
        var span = 0
        var newLine = true
        for i in points.indices.dropFirst() {
            let previous = points[i-1]
            while span+1 < spans.count && spans[span+1][0] <= previous.t { span += 1 }
            let band = paint == 0 ? (spans.isEmpty ? -1 : Int(spans[span][1])) : category(points[i])
            guard points[i].gap != true, let from = coordinates[i-1], let to = coordinates[i] else {
                newLine = true
                continue
            }
            if newLine || result.last?.band != band {
                result.append(Line(id: i, band: band, path: [from]))
                newLine = false
            }
            result[result.count-1].path.append(to)
        }
        return result
    }
    var body:some View {
        let map = MapCoordinates(correct: correctMap)
        let coordinates = points.map { map.point($0.p) }
        let remaining = (plan?.path ?? []).compactMap(map.point)
        MapReader { proxy in
        Map(interactionModes:interactive ? .all:[]) {
            ForEach(lines(coordinates)){ l in
                MapPolyline(coordinates:l.path).stroke(stroke(l.band),lineWidth:5)
            }
            ForEach(stops,id:\.self) { index in
                if let point=coordinates[index] { Marker("停留",systemImage:"pause.fill",coordinate:point).tint(.indigo) }
            }
            if remaining.count > 1 {
                MapPolyline(coordinates: remaining)
                    .stroke(Color.indigo,style:StrokeStyle(lineWidth:4,dash:[8,6]))
            }
            if let target = plan?.destination?.point, let destination = map.point(target) {
                Marker(plan?.name ?? "目的地",coordinate:destination).tint(.purple)
            }
            if let first = coordinates.first ?? nil {Marker("起",coordinate:first).tint(.green)}
            if let last = coordinates.last ?? nil {Marker(interactive ? "终":"",coordinate:last).tint(.orange)}
            if coordinates.indices.contains(cursor), let current = coordinates[cursor] {
                Annotation("",coordinate:current){
                    Circle().fill(.blue).frame(width:16,height:16).overlay(Circle().stroke(.white,lineWidth:3)).shadow(radius:3)
                }
            }
        }.mapStyle(style).id(correctMap)
            .onTapGesture { offset in
                guard let select else{return}
                var best:CGFloat=36
                var match:Int?
                for (i,p) in coordinates.enumerated() {
                    guard let p, let xy=proxy.convert(p,to:.local) else{continue}
                    let d=hypot(xy.x-offset.x,xy.y-offset.y)
                    if d<best {best=d;match=i}
                }
                if let match {select(match)}
            }
        }
    }
}

struct JourneyDetail:View {
    let trip:Journey
    var params:[String:String]
    @EnvironmentObject var garage:Garage
    @State private var url:BrowserLink?
    @State private var error:String?
    @State private var loading=false
    var query:[String:String]{params.merging(["trip":String(trip.ID)]){_,b in b}}
    var body:some View {
        ScrollView {
            VStack(spacing:16){
                Remote(key:query.descriptionForKey){client -> JourneyPage in
                    try await client.read("journal",query)
                } content:{ page in
                    if let d=page.rows.first {
                        JourneyCard(trip:d,starred:false,preview:false)
                        if let points=d.Points,points.count>1 {
                            Replay(trip:d,points:points)
                            Button("打开交互地图 · 沿用服务端底图") { Task{await openMap()} }.disabled(loading)
                            if let error {Text(error).font(.caption).foregroundStyle(.orange)}
                        }
                        Panel {
                            SectionTitle(title:"驾驶表现")
                            HStack {
                                Metric(label:"均速",value:digits(d.KM*60/d.Minutes),unit:"km/h")
                                Metric(label:"峰值",value:digits(d.Peak,0),unit:"km/h")
                                Metric(label:"静止",value:digits(d.Idle),unit:"min")
                            }
                            HStack {
                                Metric(label:"动能回收",value:digits(d.Recovered,2),unit:"kWh")
                                Metric(label:"估算电费",value:digits(d.Price,2),unit:"元")
                            }
                            if !d.Comparison.isEmpty {Divider();Text(d.Comparison).font(.footnote)}
                        }
                        if let mean=d.Mean,mean.Count>0 { RouteComparison(trip:d,mean:mean) }
                        if garage.enabled("ledger") { TripLedger(trip:d) }
                        TripNotes(trip:d)
                        PosterShare(trip:d)
                    }
                }
            }.padding().frame(maxWidth:760).frame(maxWidth:.infinity)
        }.background(Color.paper).navigationTitle("行程详情").navigationBarTitleDisplayMode(.inline)
            .toolbar{
                let stars: Set<Int> = garage.local("stars",[])
                Button("收藏",systemImage:stars.contains(trip.ID) ? "star.fill":"star"){
                    garage.store("stars",stars.symmetricDifference([trip.ID]))
                }
            }.sheet(item:$url){ TripBrowser(url:$0.url).privacyShield() }
    }
    func openMap() async {
        loading=true;defer{loading=false}
        do{
            guard let client=garage.client else{return}
            let raw:String=try await client.read("journal",query,body:Data("{}".utf8))
            guard let link=BrowserLink(raw) else{throw AccessError.address}
            url=link;error=nil
        } catch{self.error=error.localizedDescription}
    }
}

struct Replay:View {
    let trip:Journey
    let points:[Sample]
    @State var cursor=0
    @State var metric=0
    @State var speed=10
    @State var playing=false
    @State var full=false
    @State var layer=0
    @State var paint=0
    var plot:some View {
        RoutePreview(points:points,cursor:cursor,levels:trip.Levels ?? [],spans:trip.Spans ?? [],interactive:true,layer:layer,paint:paint,select:{cursor=$0;playing=false})
    }
    func reading(_ p:Sample)->Double? { [p.s,p.w,p.a,p.b][metric] }
    var controls:some View {
        VStack(spacing:10) {
            HStack {
                Button(playing ? "暂停":"回放",systemImage:playing ? "pause.fill":"play.fill"){
                    if cursor>=points.count-1 {cursor=0}
                    playing.toggle()
                }
                Slider(value:Binding(get:{Double(cursor)},set:{cursor=Int($0);playing=false}),in:0...Double(points.count-1),step:1)
                Picker("倍速",selection:$speed){ForEach([1,5,10,30,60],id:\.self){Text("\($0)×")}}
            }
            let point=points[cursor]
            Text("\(digits(point.s,0)) km/h    ·    \(digits(point.b,0))%    ·    \(digits(point.w)) kW    ·    \(digits(point.a,0)) m").font(.caption.monospacedDigit())
            HStack {
                Text(Date(timeIntervalSince1970:Double(point.t)/1000),style:.time)
                Spacer()
                Text(digits(reading(point))+" "+["km/h","kW","m","%"][metric]).bold()
            }.monospacedDigit()
        }
    }
    var body:some View {
        Panel {
            SectionTitle(title:"轨迹回放",detail:"点选轨迹查看当时数据")
            HStack {
                Picker("底图",selection:$layer) {Text("标准").tag(0);Text("卫星").tag(1);Text("混合").tag(2)}
                Picker("着色",selection:$paint){ Text("能耗").tag(0);Text("速度").tag(1);Text("海拔").tag(2);Text("回收与功率").tag(3) }
            }.pickerStyle(.menu)
            plot.frame(height:260).clipShape(RoundedRectangle(cornerRadius:16))
                .overlay(alignment:.bottomTrailing){Button("全屏",systemImage:"arrow.up.left.and.arrow.down.right"){full=true}.buttonStyle(.borderedProminent).padding()}
            if paint != 0 {
                Text(["","速度 · 30 / 60 / 90 / 120 km/h","海拔 · 100 / 200 / 300 / 400 m","功率 · 0 / 15 / 30 / 45 kW，负值为回收"][paint]+" · 绿到红").font(.caption2)
            } else {
            ScrollView(.horizontal,showsIndicators:false){HStack {
                ForEach(trip.Levels ?? [],id:\.label){ level in
                    Label {Text(level.label)} icon:{Circle().fill(level.tint).frame(width:9,height:9)}
                }
            }}.font(.caption2)
            }
            controls
            Picker("曲线",selection:$metric){ Text("速度").tag(0);Text("功率").tag(1);Text("海拔").tag(2);Text("电量").tag(3) }.pickerStyle(.segmented)
            Chart {
                ForEach(points.indices,id:\.self) { i in
                    if let value=reading(points[i]) {
                        LineMark(x:.value("采样",i),y:.value("数值",value)).foregroundStyle(Color.forest)
                    }
                }
                RuleMark(x:.value("位置",cursor)).foregroundStyle(.orange)
            }.chartXAxis(.hidden).frame(height:145)
                .chartXSelection(value:Binding<Int?>(get:{cursor},set:{if let i=$0,points.indices.contains(i){cursor=i;playing=false}}))
        }
        .fullScreenCover(isPresented:$full){VStack {plot;controls.padding()}.overlay(alignment:.topLeading){Button("完成"){full=false}.buttonStyle(.borderedProminent).padding()}.privacyShield()}
        .task(id:playing){
            guard playing else{return}
            while cursor<points.count-1 && !Task.isCancelled {
                let ms=min(2000,max(30,(points[cursor+1].t-points[cursor].t)/Int64(speed)))
                do{try await Task.sleep(for:.milliseconds(ms))}catch{return}
                cursor+=1
            }
            playing=false
        }
    }
}
