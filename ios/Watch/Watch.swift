import SwiftUI
import WatchConnectivity

final class Receiver:NSObject,ObservableObject,WCSessionDelegate {
    @Published var state=Status.empty
    override init(){
        super.init()
        if WCSession.isSupported(){WCSession.default.delegate=self;WCSession.default.activate()}
    }
    func session(_ session:WCSession,activationDidCompleteWith activationState:WCSessionActivationState,error:Error?){
        self.session(session,didReceiveApplicationContext:session.receivedApplicationContext)
    }
    func session(_ session:WCSession,didReceiveApplicationContext context:[String:Any]){
        guard let data=context["snapshot"] as? Data,let value=try? JSONDecoder().decode(Status.self,from:data) else{return}
        DispatchQueue.main.async{self.state=value}
    }
}

@main struct MileWatch:App {
    @StateObject var receiver=Receiver()
    var body:some Scene{
        WindowGroup {
            let state=receiver.state
            ScrollView{
                VStack(spacing:6){
                    Label(state.state,systemImage:"car.side.fill").font(.caption).foregroundStyle(.mint)
                    Text(state.battery).font(.system(.largeTitle,design:.rounded,weight:.bold))
                    Text(state.range).bold()
                    Text(state.lock+" · "+state.sentry).font(.caption2)
                    Text(state.detail).font(.caption)
                    Text(state.stamp).font(.caption2).foregroundStyle(.secondary)
                }.privacySensitive()
            }
        }
    }
}
