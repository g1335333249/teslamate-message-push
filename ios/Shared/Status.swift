import Foundation
#if os(iOS)
import ActivityKit
struct DriveActivity:ActivityAttributes {
    typealias ContentState = Status
    let car:Int
    let mode:String
}
#endif

struct Status:Codable,Hashable {
    var state:String
    var battery:String
    var range:String
    var lock:String
    var sentry:String
    var detail:String
    var stamp:String
    var finish:Int?
    var week:[Double]?
    var today,temperature:Double?
    static let empty=Status(state:"打开行迹同步",battery:"—",range:"—",lock:"",sentry:"",detail:"",stamp:"")
    static let key="mile.status"
    static var shared:UserDefaults? {
        #if MILE_PLUS
        UserDefaults(suiteName:"group.com.teslamatepush.mile")
        #else
        UserDefaults.standard
        #endif
    }
    static var saved:Status {
        guard let data=shared?.data(forKey:key) else{return .empty}
        return (try? JSONDecoder().decode(Status.self,from:data)) ?? .empty
    }
}
