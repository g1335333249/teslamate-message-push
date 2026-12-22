import SwiftUI
import Charts

struct BatteryCenter:View {
    @EnvironmentObject var garage:Garage
    @State private var reload=0
    var body:some View {
        let q=garage.period.query(garage.selected)
        ScrollView {
            VStack(spacing:16) {
                PeriodBar()
                if garage.period.valid {
                    Remote(key:q.descriptionForKey+String(reload)){client -> Dashboard in
                        try await client.read("dashboard",q.merging(["view":"batteryCharts"]){$1})
                    } content:{ data in
                        if let h=data.battery,let lab=data.lab {
                            summary(data,h,lab)
                            if garage.enabled("calendar") && garage.enabled("parkingTimeline") && garage.enabled("flows") {
                                EnergyMix(query:q,capacity:data.capacity,loss:lab.Loss)
                            }
                        } else {EmptyState(text:"等待电池数据，请确认后台已更新")}
                    }
                }
            }.padding().frame(maxWidth:720)
        }.background(Color.paper).navigationTitle("电池健康中心").refreshable{reload+=1}
    }
    @ViewBuilder func summary(_ d:Dashboard,_ h:Dashboard.Health,_ lab:Dashboard.Lab)->some View {
        let ratio=d.capacity.flatMap { value in d.baseline.flatMap { $0>0 ? 100*value/$0:nil } }
        VStack(alignment:.leading,spacing:14) {
            Label("估算健康度 · SOH",systemImage:"bolt.heart.fill").foregroundStyle(Color.glow)
            Text(digits(ratio,2)+"%").font(.system(size:48,weight:.semibold,design:.rounded))
            HStack {
                Metric(label:"可用容量",value:digits(d.capacity,2),unit:"kWh")
                Metric(label:"新车参考",value:digits(d.baseline,2),unit:"kWh")
                Metric(label:"满电续航",value:digits(d.full,0),unit:"km")
            }
            Text("截至所选日期 · 近 90 天 \(lab.Count) 组有效样本，至少需要 3 组。"+(lab.Source.isEmpty ? "" : "参考来源 · "+lab.Source)).font(.caption)
        }.foregroundStyle(.white).padding(20).background(Contours()).background(Color.ink).clipShape(RoundedRectangle(cornerRadius:24))
        .onAppear {if garage.period.to==garage.today,let capacity=d.capacity {garage.store("usable",capacity)}}
        Panel {
            SectionTitle(title:"容量趋势",detail:"近 12 个月 · kWh")
            SeriesChart(numbers:h.Monthly,labels:d.months ?? [],unit:"kWh")
            LabeledContent("历史满电续航估算",value:digits(lab.MinRange,0)+" – "+digits(lab.MaxRange,0)+" km")
            LabeledContent("累计等效充电循环",value:digits((d.baseline ?? d.capacity).flatMap{$0>0 ? h.Added/$0:nil},1)+" 次")
            Text("按累计充入量除以新车参考容量，缺失时使用可用容量估算。").font(.caption).foregroundStyle(.secondary)
        }
        Panel {
            SectionTitle(title:"充电习惯",detail:"按充入量")
            if h.Added>0 {
                ProgressView(value:min(1,max(0,h.Fast/h.Added))).tint(.orange)
                LabeledContent("累计快充 / 其他",value:digits(100*h.Fast/h.Added)+"% / "+digits(100*(1-h.Fast/h.Added))+"%")
            }
            LabeledContent("区间平均起止电量",value:digits(lab.Start)+"% → "+digits(lab.End)+"%")
            LabeledContent("高电量停放 ≥90%",value:digits(lab.HighHours)+" h")
            LabeledContent("低电量停放 ≤20%",value:digits(lab.LowHours)+" h")
            Text("仅统计非行驶定位样本间隔在 15 分钟内的可观测时段，可能包含充电。休眠期间可能缺失。").font(.caption).foregroundStyle(.secondary)
        }
    }
}

struct EnergyMix:View {
    let query:[String:String]
    let capacity,loss:Double?
    struct Slice:Identifiable {let id:String;let value:Double}
    var body:some View {
        Remote(key:query.descriptionForKey){client -> [Slice] in
            let drive:Dashboard=try await client.read("dashboard",query.merging(["view":"calendar"]){$1})
            let park:Dashboard=try await client.read("dashboard",query.merging(["view":"parkingTimeline"]){$1})
            var values=[Slice]()
            if drive.days.allSatisfy({$0.Missing==0}) {values.append(Slice(id:"行驶净耗电",value:drive.days.reduce(0){$0+$1.KWh}))}
            if let capacity {
                values.append(Slice(id:"哨兵期间",value:capacity*Double(park.days.reduce(0){$0+$1.Sentry})/100))
                values.append(Slice(id:"待机期间",value:capacity*Double(park.days.reduce(0){$0+$1.Standby})/100))
            }
            if let loss {values.append(Slice(id:"充电损耗",value:loss))}
            return values.filter{$0.value>0}
        } content:{values in
            Panel {
                SectionTitle(title:"已观测电量去向",detail:"kWh")
                if !values.isEmpty {
                    Chart(values){ s in
                        SectorMark(angle:.value("耗电",s.value),innerRadius:.ratio(0.66),angularInset:2)
                            .foregroundStyle(by:.value("用途",s.id))
                    }.frame(height:195)
                    ForEach(values){s in LabeledContent(s.id,value:digits(s.value,2)+" kWh")}
                }
                Text("仅统计有有效数据的项目。停车掉电按容量折算，哨兵期间可能包含其他用电。").font(.caption).foregroundStyle(.secondary)
            }
        }
    }
}

struct PowerTrace: Decodable {
    let Points:[[Double]]
    let Minutes:Double?
    let Bands:[Double?]
}

struct LiveChargeGraph: View {
    @EnvironmentObject var garage:Garage
    let fallback:[Double]
    @State private var data:PowerTrace?
    var body:some View {
        VStack(alignment:.leading,spacing:4) {
            if let data,!data.Points.isEmpty {
                Chart(data.Points.indices,id:\.self){i in
                    LineMark(x:.value("分钟",data.Points[i][0]),y:.value("功率",data.Points[i][1]))
                }.chartYAxis(.hidden).chartXAxis(.hidden).frame(height:70)
                Text("本次充电 · \(digits(data.Points.last?.first,0)) 分钟").font(.caption2)
            } else {
                Chart(fallback.indices,id:\.self){i in LineMark(x:.value("采样",i),y:.value("功率",fallback[i]))}
                    .chartXAxis(.hidden).chartYAxis(.hidden).frame(height:64)
                Text("最近前台采样").font(.caption2)
            }
        }.foregroundStyle(Color.glow).task(id:String(garage.overview?.now.prefix(16) ?? "")) {
            guard let client=garage.client else{return}
            var q=Period(today:garage.today).query(garage.selected);q["curve"]="0"
            let value:PowerTrace?=try? await client.read("dashboard",q)
            if !Task.isCancelled {data=value}
        }
    }
}

struct ChargeCompare: View {
    @EnvironmentObject var garage:Garage
    let rows:[Finance.Bill]
    @State private var a=0
    @State private var b=1
    func chooser(_ label:String,_ binding:Binding<Int>)->some View {
        Picker(label,selection:binding){
            ForEach(rows.indices,id:\.self){ i in Text(rows[i].Date+" "+rows[i].Station).tag(i) }
        }
    }
    var body:some View {
        let ids = [a,b].filter{rows.indices.contains($0)}
        List {
            chooser("A",$a)
            if rows.count>1 {chooser("B",$b)}
            Remote(key:ids.map{String(rows[$0].ID)}.joined(separator:",")){client -> [PowerTrace] in
                var result=[PowerTrace]()
                for i in ids {
                    var q=garage.period.query(garage.selected);q["curve"]=String(rows[i].ID)
                    let trace:PowerTrace=try await client.read("dashboard",q)
                    result.append(trace)
                }
                return result
            } content:{ traces in
                Chart {
                    ForEach(traces.indices,id:\.self){i in
                        ForEach(traces[i].Points.indices,id:\.self){ j in
                            let point=traces[i].Points[j]
                            LineMark(x:.value("分钟",point[0]),y:.value("kW",point[1]))
                                .foregroundStyle(by:.value("充电",i==0 ? "A":"B"))
                        }
                    }
                }.frame(height:215).chartXAxisLabel("充电时间 · 分钟").chartYAxisLabel("kW")
                ForEach(traces.indices,id:\.self){ i in
                    Section(i==0 ? "A · 分区间平均功率":"B · 分区间平均功率"){
                        LabeledContent("10% → 80%",value:digits(traces[i].Minutes)+" min")
                        ForEach(traces[i].Bands.indices,id:\.self){j in
                            LabeledContent("\(20*j)% – \(20*(j+1))%",value:digits(traces[i].Bands[j])+" kW")
                        }
                    }
                }
            }
        }.navigationTitle("充电曲线对比")
    }
}

struct EnergyRank:View {
    let rows:[Finance.Bill]
    @State private var mode=0
    static func price(_ bills:[Finance.Bill])->Double? {
        var paid=0.0,units=0.0
        for bill in bills {
            if let cost=bill.Cost,let q=bill.billingEnergy(useAdded:false){paid+=cost;units+=q}
        }
        return units>0 ? paid/units:nil
    }
    static func reference(_ bill:Finance.Bill,from all:[Finance.Bill])->Double? {
        guard let key=bill.Key,!key.isEmpty else{return nil}
        return price(all.filter{$0.Key==key && $0.Date<bill.Date})
    }
    func score(_ bills:[Finance.Bill])->Double? {
        switch mode {
        case 0:return Self.price(bills)
        case 1:
            let valid=bills.filter{($0.Minutes ?? 0)>0 && $0.Added != nil}
            let t=valid.reduce(0){$0+($1.Minutes ?? 0)}
            return t>0 ? valid.reduce(0){$0+($1.Added ?? 0)}*60/t:nil
        case 2:
            let valid=bills.filter{($0.Used ?? 0)>0 && $0.Added != nil}
            let used=valid.reduce(0){$0+($1.Used ?? 0)}
            return used>0 ? 100*(1-valid.reduce(0){$0+($1.Added ?? 0)}/used):nil
        default:return Double(bills.count)
        }
    }
    struct Entry:Identifiable {let id,name:String;let value:Double}
    var ranking:[Entry] {
        let groups=Dictionary(grouping:rows.filter{!($0.Key ?? "").isEmpty},by:{$0.Key ?? ""})
        return groups.compactMap{ key,bills -> Entry? in
            guard let value=score(bills),let name=bills.first?.Station else{return nil}
            return Entry(id:key,name:name,value:value)
        }.sorted{mode==0 || mode==2 ? $0.value<$1.value:$0.value>$1.value}
    }
    var body:some View {
        Section("区间充电站排行") {
            Picker("排行",selection:$mode){Text("单价").tag(0);Text("均功率").tag(1);Text("损耗").tag(2);Text("次数").tag(3)}.pickerStyle(.segmented)
            ForEach(ranking.prefix(10)){item in
                LabeledContent(item.name,value:digits(item.value,mode==3 ? 0:2)+[" 元/kWh"," kW","%"," 次"][mode])
            }
        }
    }
}
