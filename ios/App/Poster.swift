import SwiftUI

struct PosterShare:View {
    let trip:Journey
    @State var show=false
    @State var poster:Image?
    @State var error=false
    @EnvironmentObject var garage:Garage
    var body:some View {
        Panel {
            SectionTitle(title:"行程海报")
            Toggle("包含起终点名称",isOn:$show).onChange(of:show){poster=nil}
            Text("海报不含定位坐标或地图链接。").font(.caption).foregroundStyle(.secondary)
            if let poster {
                poster.resizable().scaledToFit().clipShape(RoundedRectangle(cornerRadius:16))
                ShareLink(item:poster,preview:SharePreview("行迹",image:poster)){Label("分享海报",systemImage:"square.and.arrow.up")}
            } else {
                Button("生成预览"){
                    let renderer=ImageRenderer(content:canvas.environment(\.colorScheme,.dark))
                    renderer.scale=3
                    if let image=renderer.uiImage{poster=Image(uiImage:image)}else{error=true}
                }
                if error{Text("生成失败，请重试。")}
            }
        }
    }
    var canvas:some View {
        VStack(alignment:.leading,spacing:24){
            HStack{Text("行迹").font(.title.bold());Spacer();Text(String(trip.Start.prefix(10))).font(.headline)}
            Text("DRIVE  JOURNAL").tracking(4).font(.caption.bold()).foregroundStyle(Color.glow)
            Text(digits(trip.KM,2)+" km").font(.system(size:50,weight:.bold,design:.rounded)).monospacedDigit()
            TouringCar(paint:garage.profile.paint,extended:garage.profile.model.contains("Y L"))
            if show {Text(trip.title).font(.title3.bold())}
            Text("行驶 "+digits(trip.Minutes,0)+" 分钟 · 均速 "+digits(trip.KM*60/trip.Minutes)+" km/h")
            Divider().overlay(.white)
            HStack {
                Metric(label:"耗电量",value:digits(trip.Energy,2),unit:"kWh")
                Metric(label:"能耗",value:digits(trip.efficiency,0),unit:"Wh/km")
                Metric(label:"续航达成率",value:digits(trip.Achievement,2),unit:"%")
            }
        }.foregroundStyle(.white).padding(32).frame(width:420).background(Contours())
            .background(LinearGradient(colors:[Color(red:0,green:0.36,blue:0.33),Color.ink],startPoint:.topTrailing,endPoint:.bottomLeading))
    }
}
