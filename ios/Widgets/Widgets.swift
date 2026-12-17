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
    var body:some View {
        Group{
            switch family{
            case .accessoryCircular:
                VStack {Image(systemName:"bolt.car");Text(value.battery).font(.caption.bold())}
            case .accessoryRectangular:
                VStack(alignment:.leading){Text(value.battery+"  "+value.range).bold();Text(value.stamp).font(.caption2)}
            default:
                VStack(alignment:.leading,spacing:6){
                    Label(value.state,systemImage:"car.side.fill").font(.caption.bold())
                    HStack(alignment:.firstTextBaseline){Text(value.battery).font(.title.bold());Text(value.range).font(.caption)}
                    Text(value.lock+"  "+value.sentry).font(.caption2)
                    if family == .systemMedium{Text(value.detail).font(.caption)}
                    Text(value.stamp).font(.caption2)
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
            .supportedFamilies([.systemSmall,.systemMedium,.accessoryCircular,.accessoryRectangular])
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
