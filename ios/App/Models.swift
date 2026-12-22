import Foundation

struct Overview: Codable {
    let connected: Bool
    let cars: [Vehicle]
    let now: String
    let commands: [String]
    let flags: [String: Bool]
}

struct Vehicle: Identifiable, Codable {
    var live: LiveState?
    let id: Int
    let name: String
    let state: String
    let offline: Bool
    let battery: Int?
    let range, km, speed, inside, outside: Double?
    let sentry, locked: Bool?
    let batteryAt: String?
    var status: String {
        if offline { return "离线" }
        return ["online":"在线", "asleep":"休眠", "driving":"行驶中", "charging":"充电中",
                "offline":"离线", "suspended":"暂停采集"][state] ?? "等待上报"
    }
}

struct WeekDay: Codable, Identifiable {
    let Day: String
    let KM, Energy: Double?
    let Sentry: Int
    var id: String { Day }
}

struct Card: Decodable {
    struct TextValue: Decodable { let content: String }
    struct Header: Decodable { let title: TextValue; let template: String }
    struct Column: Decodable { let elements: [Element] }
    struct Element: Decodable {
        let tag: String
        let text, alt: TextValue?
        let content, url: String?
        let actions: [Element]?
        let columns: [Column]?
        let elements: [TextValue]?
    }
    let header: Header
    let elements: [Element]?
}

struct DaySummary: Decodable, Identifiable {
    let Day: String
    let Drives, Sentry, Standby, Missing: Int
    let KM, KWh, Minutes: Double
    var id: String { Day }
}

struct Dashboard: Decodable {
    struct Health: Decodable { let Added, Fast: Double; let Monthly: [Double?] }
    struct Parking: Decodable { let Start, End: String; let Minutes, On: Int; let Loss: Int? }
    struct Drain: Decodable { let At, Kind: String; let Loss: Int }
    struct Month:Decodable {let KM,KWh,Drop,Paired:Double}
    let byMonth:[String:Month]?
    let farthest:String?
    let previous, longest, best, peak, totalKM, hours, capacity, full, baseline, odometerRatio: Double?
    let db: Bool
    let days: [DaySummary]
    let parking: [Parking]?
    let drains: [Drain]?
    struct Lab:Decodable {
        let Count:Int
        let Source:String
        let Start,End,Loss,MinRange,MaxRange,HighHours,LowHours:Double?
    }
    let lab:Lab?
    let battery: Health?
    let months, journeys: [String]?
    let temperature, speed: String?
}

struct Expense: Codable, Identifiable {
    enum CodingKeys: String, CodingKey {
        case recordID = "ID"
        case Day, Category, Note, Session, Amount, Extras, Interval, Items, Trip
    }

    var id: String { recordID + Category + String(Session) }
    var recordID = ""
    var Day: String
    var Category: String
    var Note = ""
    var Session = 0
    var Amount = 0.0
    var Extras:Fees?
    var Interval:Int?
    var Items:[Expense]?
    var Trip:Int?
}

struct Fees:Codable {
    let Service,Parking,Discount:Double
    let Basis,Rate:String
}
struct Finance: Decodable {
    let AllKM,AllTotal:Double?
    let Unpriced:Int?
    let Fuel:Double?
    let Monthly:[String:Double]?
    let Rules:[Expense]?
    struct Bill: Decodable {
        let ID: Int
        var EndAt:Int? = nil
        var Minutes:Double? = nil
        let Date, Station: String
        let Added, Used, Cost, Peak: Double?
        let Manual, Home: Bool
        let Extras:Fees?
        let Estimate:Double?
        let Key:String?
        var rateKey:String { (Key ?? "").isEmpty ? "rate":"rate."+(Key ?? "") }
    }
    struct Station: Decodable {
        let Key, Name: String
        let Count, Priced: Int
        let KWh, Cost, Peak: Double
        let Star: Bool
    }
    let Expenses: [Expense]?
    let Bills: [Bill]?
    let Stations: [Station]?
    let Categories: [String: Double]
    let KM, Electric, Other, Added, Total, YearTotal, Budget: Double
    let Missing: Int
    let Summary: [String]?
}

struct Atlas: Decodable {
    struct Point: Decodable { let p: [Double]; let gap: Bool? }
    struct Trip: Decodable { let ID: Int; let Date: String; let KM: Double; let Points: [Point]? }
    let Trips: [Trip]?
    let Cities: [String: Int]?
    let Count: Int
}

struct Preferences: Codable, Equatable {
    let Revision: Int
    var Flags: [String: Bool]
    var Values: [String: String]
}

struct SettingsResult: Decodable {
    struct Field: Decodable, Identifiable {
        let Group, Key, Default, Label: String
        let Switch: Bool
        var id: String { Key }
    }
    let fields: [Field]
    let settings: Preferences
    let database, maps, chats: Bool
    var groups: [String] {
        fields.reduce(into: [String]()) { if !$0.contains($1.Group) { $0.append($1.Group) } }
    }
}

struct Delivery: Decodable {
    let ID: UInt64
    let Car, Failures: Int
    let Kind, Status, Error, At, Retry: String
}

struct SharedLink: Decodable {
    let Token, Expires: String
    let Live: Bool
}

struct Diagnostics: Decodable {
    struct Audit: Decodable { let At, Action, Source: String }
    let version: String
    let minutes: Int
    let requests, failures, count, slow: Int?
    let avg: Double?
    let audit: [Audit]?
}

extension String {
    var timestamp: String {
        guard !hasPrefix("0001"), count >= 16 else { return "等待上报" }
        return prefix(16).replacingOccurrences(of: "T", with: " ")
    }
}

func digits(_ value: Double?, _ places: Int = 1) -> String {
    guard let value, value.isFinite else { return "—" }
    return String(format: "%.*f", places, value)
}

// Calendar selections represent the server's civil dates, never UTC instants.
struct Period: Equatable {
    var start, end: Date
    static func formatter() -> DateFormatter {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.calendar = Calendar(identifier: .gregorian)
        f.dateFormat = "yyyy-MM-dd"
        return f
    }
    init(today: String) {
        let f = Self.formatter()
        end = f.date(from: String(today.prefix(10))) ?? Date()
        start = f.date(from: String(f.string(from: end).prefix(8)) + "01") ?? end
    }
    var from: String { Self.formatter().string(from: start) }
    var to: String { Self.formatter().string(from: end) }
    var valid: Bool {
        let calendar = Calendar(identifier: .gregorian)
        return from <= to && end < (calendar.date(byAdding: .year, value: 1, to: start) ?? start)
    }
    func query(_ car: Int) -> [String: String] { ["car": String(car), "from": from, "to": to] }
}

struct Sample: Codable {
    let p: [Double]
    let t: Int64
    let s, a, b, w: Double?
    let gap: Bool?
}

extension Period {
    static func quick(_ name:String,today:String)->Period {
        var p=Period(today:today)
        var c=Calendar(identifier:.gregorian);c.firstWeekday=2
        let day=p.end
        switch name {
        case "今天": p.start=day
        case "昨天": p.start=c.date(byAdding:.day,value:-1,to:day) ?? day;p.end=p.start
        case "本周","上周":
            p.start=c.dateInterval(of:.weekOfYear,for:day)?.start ?? day
            if name=="上周" {p.end=c.date(byAdding:.day,value:-1,to:p.start) ?? day;p.start=c.date(byAdding:.day,value:-7,to:p.start) ?? day}
        case "上月": p.end=c.date(byAdding:.day,value:-1,to:p.start) ?? day;p.start=c.date(byAdding:.month,value:-1,to:p.start) ?? day
        case "今年": p.start=c.dateInterval(of:.year,for:day)?.start ?? day
        default: break
        }
        return p
    }
}
