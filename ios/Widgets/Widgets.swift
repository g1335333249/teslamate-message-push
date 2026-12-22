import SwiftUI
import ActivityKit
import WidgetKit

struct StatusEntry:TimelineEntry {
    let date:Date
    let snapshot:Status
}
struct Provider:TimelineProvider {
    func placeholder(in context:Context)->StatusEntry {StatusEntry(date:.now,snapshot:.empty)}
    func getSnapshot(in context:Context,completion:@escaping(StatusEntry)->Void) {
        completion(StatusEntry(date:.now,snapshot:.saved))
    }
    func getTimeline(in context:Context,completion:@escaping(Timeline<StatusEntry>)->Void) {
        completion(Timeline(entries:[StatusEntry(date:.now,snapshot:.saved)],policy:.after(Date().addingTimeInterval(900))))
    }
}
struct Glance:View{
    @Environment(\.widgetFamily) var family
    let value:Status
    @ViewBuilder var artwork:some View {
        if let finish=value.finish { VehicleArtwork(finish:VehicleFinish(rawValue:finish) ?? .pearl) }
    }
    var body:some View {
        Group{
            switch family{
            case .accessoryCircular:
                Gauge(value:min(1,max(0,(Double(value.battery.dropLast()) ?? 0)/100))) {
                    Image(systemName:"bolt.car")
                } currentValueLabel: { Text(value.battery).font(.caption.bold()) }.gaugeStyle(.accessoryCircular)
            case .accessoryRectangular:
                VStack(alignment:.leading){Text(value.battery+"  "+value.range).bold();Text(value.stamp).font(.caption2)}
            default:
                VStack(alignment:.leading,spacing:6){
                    HStack {
                        Label(value.state,systemImage:"car.side.fill").font(.caption.bold())
                        Spacer()
                        if let t=value.temperature,family != .systemSmall {Text("车内 \(t,specifier:"%.1f")°").font(.caption)}
                    }
                    HStack(alignment:.firstTextBaseline){Text(value.battery).font(.title.bold());Text(value.range).font(.caption)}
                    if family == .systemSmall {
                        artwork
                    } else {
                        HStack{
                            VStack(alignment:.leading,spacing:4) {
                                Text(value.lock+"  "+value.sentry).font(.caption2)
                                if !value.detail.isEmpty {Text(value.detail).font(.caption2)}
                            }
                            artwork.frame(maxWidth:family == .systemLarge ? 185:127)
                        }
                    }
                    if family == .systemLarge {
                        Divider().overlay(.white.opacity(0.3))
                        if let today=value.today {Text("今日 \(today,specifier:"%.1f") km").font(.headline)}
                        Text("近七日里程").font(.caption2)
                        let days=value.week ?? []
                        HStack(alignment:.bottom,spacing:8){
                            ForEach(days.indices,id:\.self){i in
                                let h=days[i]/max(1,days.max() ?? 1)
                                Capsule().fill(Color.mint.opacity(0.45+h*0.55)).frame(height:4+CGFloat(h)*40)
                            }
                        }.frame(height:44,alignment:.bottom)
                    }
                    Text(value.stamp).font(.caption2).opacity(0.8)
                }.minimumScaleFactor(0.65).foregroundStyle(.white)
            }
        }.privacySensitive().containerBackground(for:.widget){
            LinearGradient(colors:[Color(red:0.02,green:0.12,blue:0.16),Color(red:0.04,green:0.42,blue:0.38)],startPoint:.bottomLeading,endPoint:.topTrailing)
        }
    }
}
struct GarageWidget:Widget {
    var body:some WidgetConfiguration {
        StaticConfiguration(kind:"Mile",provider:Provider()){entry in Glance(value:entry.snapshot)}
            .configurationDisplayName("行迹 · 车况").description("手机上次同步的车况")
            .supportedFamilies([.systemSmall,.systemMedium,.systemLarge,.accessoryCircular,.accessoryRectangular])
    }
}
struct Island:Widget {
    var body:some WidgetConfiguration {
        ActivityConfiguration(for:DriveActivity.self){context in
            HStack {
                Image(systemName:"bolt.car.fill").foregroundStyle(.mint).font(.title)
                VStack(alignment:.leading){Text(context.state.state).bold();Text(context.state.detail).font(.caption);Text(context.state.stamp).font(.caption2)}
                Spacer()
                VStack{Text(context.state.battery).font(.title2.bold());Text(context.state.range).font(.caption)}
            }.padding().foregroundStyle(.white).activityBackgroundTint(Color(red:0.02,green:0.16,blue:0.19))
        } dynamicIsland:{context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading){Label(context.state.state,systemImage:"car.fill")}
                DynamicIslandExpandedRegion(.trailing){Text(context.state.battery).foregroundStyle(.mint)}
                DynamicIslandExpandedRegion(.bottom){Text(context.state.detail+" · "+context.state.stamp).font(.caption)}
            } compactLeading:{Image(systemName:"bolt.car.fill").foregroundStyle(.mint)}
              compactTrailing:{Text(context.state.battery)}
              minimal:{Text(context.state.battery).font(.caption2)}
        }
    }
}
@main struct MileWidgets:WidgetBundle {
    var body:some Widget {GarageWidget();Island()}
}
