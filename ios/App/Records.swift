import SwiftUI
import Charts

struct BatterySummary:View {
    let data:Dashboard
    let added:Double
    @EnvironmentObject var garage:Garage
    var body:some View {
        let basis=data.baseline ?? Double(garage.profile.capacity)
        if let cap=data.capacity,let ref=basis,ref>=cap,cap>0 {
            Gauge(value:cap/ref){Text("估算 SOH")} currentValueLabel:{Text(digits(cap/ref*100)+"%")}
                .gaugeStyle(.accessoryLinearCapacity).tint(Color.forest)
            Text("估算健康度 "+digits(cap/ref*100,2)+"% · 新车基准 "+digits(ref)+" kWh").font(.caption)
        }
        HStack {
            Metric(label:"可用容量",value:digits(data.capacity),unit:"kWh")
            Metric(label:"满电表显",value:digits(data.full,0),unit:"km")
            Metric(label:"等效循环",value:digits((basis ?? data.capacity).flatMap{$0>0 ? added/$0:nil}),unit:"次")
        }
    }
}

struct RecordsPanel:View {
    @EnvironmentObject var garage:Garage
    @State var mode="本月"
    var body:some View {
        VStack {
            Picker("统计区间",selection:$mode){
                ForEach(["今天","本周","本月","今年"],id:\.self){Text($0)}
            }.pickerStyle(.segmented)
            let p=Period.quick(mode,today:garage.today)
            Remote(key:garage.scope+p.from+p.to){client -> Dashboard in
                var q=p.query(garage.selected);q["view"]="recordsMobile"
                return try await client.read("dashboard",q)
            } content:{d in
                if d.db {summary(d)} else {EmptyState(text:"等待连接 TeslaMate 数据库")}
            }
        }
    }
    @ViewBuilder func summary(_ d:Dashboard)->some View {
        let km=d.days.reduce(0){$0+$1.KM}
        let energy=d.days.reduce(0){$0+$1.KWh}
        let paired=d.days.allSatisfy{$0.Missing==0}
        Panel {
            SectionTitle(title:"行驶里程",detail:"按出发日统计")
            Text(digits(km,1)+" km").font(.system(.largeTitle,design:.rounded,weight:.bold)).foregroundStyle(Color.forest)
            if let prev=d.previous,prev>0 {
                let diff=(km/prev-1)*100
                Text("比此前等长时段 "+(diff>=0 ? "增加 ":"减少 ")+digits(abs(diff))+"%").font(.caption)
            }
            HStack {
                Metric(label:"行程",value:String(d.days.reduce(0){$0+$1.Drives}),unit:"段")
                Metric(label:"能耗",value:digits(paired && km>0 ? energy*1000/km:nil,0),unit:"Wh/km")
                Metric(label:"净耗电",value:digits(paired ? energy:nil),unit:"kWh")
            }
            if mode=="今年" {YearGrid(days:d.days)}
            else if mode != "今天" {
                SeriesChart(numbers:d.days.map{$0.KM},labels:d.days.map{String($0.Day.suffix(5))},unit:"km")
            }
            if let ratio=d.odometerRatio {
                Text("里程表里程 ÷ 表显缩减  "+digits(ratio,2)+"% · 单程详情按 GPS 计算").font(.caption).foregroundStyle(.secondary)
            }
            DisclosureGroup("个人纪录 · 全部历史") {
                VStack(spacing:14) {
                    LabeledContent("最长行程",value:digits(d.longest)+" km")
                    LabeledContent("最低能耗 · ≥5 km",value:digits(d.best,0)+" Wh/km")
                    if let city=d.farthest {
                        LabeledContent("最远到访城市",value:city)
                        Text("从首次有定位的出发点到各次行程终点的直线距离").font(.caption2).foregroundStyle(.secondary)
                    }
                    LabeledContent("最高充电功率",value:digits(d.peak)+" kW")
                    LabeledContent("驾驶时间",value:digits(d.hours)+" 小时")
                    LabeledContent("累计里程",value:digits(d.totalKM)+" km")
                    LabeledContent("约绕地球",value:digits(d.totalKM.map{$0/40075},2)+" 圈")
                }.font(.subheadline).padding(.top)
            }
        }
    }
}

struct YearGrid:View {
    let days:[DaySummary]
    var body:some View {
        let offset=TripCalendar(days:days).offset
        ScrollView(.horizontal,showsIndicators:false){
            LazyHGrid(rows:Array(repeating:GridItem(.fixed(13),spacing:3),count:7),spacing:3) {
                ForEach(0..<offset,id:\.self){_ in Color.clear.frame(width:13,height:13)}
                ForEach(days) { day in
                    NavigationLink {QueryView(name:"查行程",day:day.Day)} label:{
                        RoundedRectangle(cornerRadius:3).fill(Color.forest.opacity(day.KM>0 ? min(1,0.24+day.KM/120):0.07)).frame(width:13,height:13)
                    }.buttonStyle(.plain).accessibilityLabel(day.Day+" "+digits(day.KM)+"公里")
                }
            }
        }.defaultScrollAnchor(.trailing)
        Text("从年初到今天 · 颜色越深，行驶越远").font(.caption).foregroundStyle(.secondary)
    }
}

struct MonthlyPerformance:View {
    let groups:[String:Dashboard.Month]
    @State var range=false
    var body:some View {
        let keys=groups.keys.sorted()
        Panel {
            Picker("月度趋势",selection:$range){
                Text("月均能耗").tag(false)
                Text("表显达成率").tag(true)
            }.pickerStyle(.segmented)
            let numbers:[Double?]=keys.map{key in
                guard let x=groups[key] else{return nil}
                if range {return x.Drop>0 ? x.Paired*100/x.Drop:nil}
                return x.KM>0 ? x.KWh*1000/x.KM:nil
            }
            SeriesChart(numbers:numbers,labels:keys,unit:range ? "%":"Wh/km")
            Text(range ? "月度按里程表里程与表显缩减计算，单程详情使用 GPS 里程。" : "按选定区间内有能耗读数的行程计算。").font(.caption).foregroundStyle(.secondary)
        }
    }
}
