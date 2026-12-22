import XCTest
@testable import Mile

final class MileTests: XCTestCase {
    func testParkingFreeWindowAndCap() {
        var note=ParkingNote()
        note.free="30";note.hourly="6";note.cap="10"
        XCTAssertEqual(note.estimate(1800),0)
        XCTAssertEqual(note.estimate(1801),6)
        XCTAssertEqual(note.estimate(5401),10)
        note.hourly="-1"
        XCTAssertNil(note.estimate(1200))
    }
    func testLegacyChargeAndStatus() throws {
        let old=Data(#"{"ID":4,"Date":"2026-12-11","Station":"A","Home":false,"Manual":false}"#.utf8)
        let b=try JSONDecoder().decode(Finance.Bill.self,from:old)
        XCTAssertNil(b.Minutes)
        XCTAssertNil(b.EndAt)
    }

    @MainActor func testMapProjectionOnlyAtDisplay() throws {
        let beijing = [39.916527, 116.397128]
        let map = MapCoordinates(correct: true)
        // Reference from the server's gcj02 transform, in latitude/longitude order.
        let displayed = try XCTUnwrap(map.point(beijing))
        XCTAssertEqual(displayed.latitude, 39.917930749, accuracy: 0.0000001)
        XCTAssertEqual(displayed.longitude, 116.403372494, accuracy: 0.0000001)
        let raw = try XCTUnwrap(MapCoordinates(correct: false).point(beijing))
        XCTAssertEqual(raw.latitude, beijing[0])
        XCTAssertEqual(raw.longitude, beijing[1])
        for p in [[51.5, -0.1], [22.28, 114.16], [25.04, 121.56], [35.68, 139.69]] {
            let overseas = try XCTUnwrap(map.point(p))
            XCTAssertEqual(overseas.latitude, p[0])
            XCTAssertEqual(overseas.longitude, p[1])
        }
        XCTAssertNil(map.point([]))
        XCTAssertNil(map.point([116, 39]))
        let points = [Atlas.Point(p: beijing, gap: nil), Atlas.Point(p: [39.92, 116.4], gap: nil)]
        let trips = [Atlas.Trip(ID: 1, Date: "", KM: 1, Points: points)]
        let first = try XCTUnwrap(RouteAtlas.segments(trips, map: map).first?.points.first)
        XCTAssertEqual(first.longitude, displayed.longitude)
        XCTAssertTrue(RouteAtlas.density(trips, map: map).contains { $0.point.latitude == displayed.latitude })
        XCTAssertEqual(points.first?.p, beijing)
    }

    func testTireHistorySurvivesRefreshAndIgnoresStaleResponses() throws {
        var state = TireHistory()
        let row = TireSample(At: "2026-12-17T08:00:00+08:00", Raw: [2.5, 2.6, 2.7, 2.8])
        let first = try XCTUnwrap(state.begin(scope: "car1", key: "08", force: false))
        state.finish(first, key: "08", rows: [row])
        XCTAssertNil(state.begin(scope: "car1", key: "08", force: false))
        let next = try XCTUnwrap(state.begin(scope: "car1", key: "09", force: false))
        XCTAssertEqual(state.rows, [row])
        let forced = try XCTUnwrap(state.begin(scope: "car1", key: "09", force: true))
        state.finish(next, key: "09", rows: [])
        state.fail(forced, message: "offline")
        XCTAssertEqual(state.rows, [row])
        XCTAssertEqual(state.message, "offline")
        XCTAssertNotNil(state.begin(scope: "car2", key: "08", force: false))
        XCTAssertNil(state.rows)
        XCTAssertNil(state.message)
    }

    func testTireHistoryRequiresFourWheelsAndUniqueDays() throws {
        var history = TireHistory()
        let id = try XCTUnwrap(history.begin(scope: "car", key: "day", force: false))
        let earlier = TireSample(At: "2026-12-17T10:00:00Z", Raw: [2.7, 2.5, 2.5, 2.7])
        let latest = TireSample(At: "2026-12-17T11:00:00Z", Raw: [2.6, 2.5, 2.5, 2.7])
        history.finish(id, key: "day", rows: [
            latest, earlier, TireSample(At: "2026-12-16T10:00:00Z", Raw: [2.7]),
            TireSample(At: "2026-12-15T10:00:00Z", Raw: [2.7, 2.5, 0, 2.7])
        ])
        XCTAssertEqual(history.rows, [latest])
    }

    func testChargeCost() {
        XCTAssertEqual(ChargeCost.total("38.85"), 38.85)
        XCTAssertEqual(ChargeCost.total("0,55", kWh: 24.22), 13.32)
        XCTAssertEqual(ChargeCost.total("0.555555", kWh: 30), 16.67)
        XCTAssertEqual(ChargeCost.total("1.005", kWh: 1), 1.01)
        XCTAssertEqual(ChargeCost.total("0", kWh: 25), 0)
        XCTAssertNil(ChargeCost.total("1.005"))
        XCTAssertNil(ChargeCost.total("0.5", kWh: 0))
        for text in ["", ".", "-1", "1e3", "0.1234567", "1.2.3", "1000000000"] {
            XCTAssertNil(ChargeCost.total(text, kWh: 1))
        }
    }

    func testAddress() throws {
        for name in ["EXAMPLE.org", "https://example.org:443/admin", "https://example.org/admin/"] {
            XCTAssertEqual(try AdminClient.endpoint(name).absoluteString, "https://example.org/admin/")
        }
        for name in ["http://example.org", "https://foo@example.org", "https://example.org/x",
                     "https://example.org/admin?token=bad", "https://example.org/#x", ""] {
            XCTAssertThrowsError(try AdminClient.endpoint(name))
        }
        XCTAssertNil(BrowserLink("javascript:alert(1)"))
        XCTAssertNil(BrowserLink("http://example.org"))
    }

    func testAPIContractAndMissingValues() throws {
        let json = #"{"connected":false,"cars":[{"id":1,"name":"Car","state":"","offline":true,"km":null}],"commands":[],"now":"2026-12-15T23:00:00-08:00","flags":{"maps":true}}"#
        let value = try JSONDecoder().decode(Overview.self, from: Data(json.utf8))
        XCTAssertEqual(value.cars.first?.status, "离线")
        XCTAssertEqual(digits(value.cars.first?.km), "—")
        let period = Period(today: value.now)
        XCTAssertEqual(period.from, "2026-12-01")
        XCTAssertEqual(period.to, "2026-12-15")
        let raw = #"{"Revision":2,"Values":{"future":"x"},"Flags":{"unknown":true}}"#
        let prefs = try JSONDecoder().decode(Preferences.self, from: Data(raw.utf8))
        XCTAssertEqual(try JSONDecoder().decode(Preferences.self, from: JSONEncoder().encode(prefs)), prefs)
    }

    @MainActor func testPrivacyGapsAndCSV() async {
        let points = (0..<4).map { Atlas.Point(p: [30.0, 110 + Double($0)], gap: $0 == 2) }
        let lines = RouteAtlas.segments([Atlas.Trip(ID: 1, Date: "", KM: 3, Points: points)])
        XCTAssertEqual(lines.map { $0.points.count }, [2, 2])
        let csv = CSVShare.encode([["=2+2", "a,\"b", "-5"]])
        XCTAssertTrue(String(decoding: csv, as: UTF8.self).contains("\"'=2+2\",\"a,\"\"b\",\"-5\""))
    }

    @MainActor func testCookieAndSingleRenewal() async throws {
        let conf = URLSessionConfiguration.ephemeral
        conf.protocolClasses = [Stub.self]
        let client = AdminClient(try AdminClient.endpoint("example.org"), configuration: conf)
        client.remember = true
        client.savedPassword = { _ in "fake" }
        try await client.login("fake")
        async let first = client.data("overview")
        async let second = client.data("week")
        let values = try await [first, second]
        XCTAssertEqual(values, [Data("ok".utf8), Data("ok".utf8)])
        XCTAssertEqual(Stub.logins, 2)
        client.close()
    }
}

private final class Stub: URLProtocol {
    static var logins = 0
    private static let lock = NSLock()
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}
    override func startLoading() {
        XCTAssertEqual(request.value(forHTTPHeaderField: "X-TeslaMate"), "admin")
        var headers: [String:String] = [:]
        let code: Int
        let url = request.url!
        if url.path == "/admin/login" {
            Self.lock.lock()
            Self.logins += 1
            headers["Set-Cookie"] = "tm_admin=value\(Self.logins); Path=/admin/; Max-Age=28800; HttpOnly; Secure; SameSite=Strict"
            Self.lock.unlock()
            code = 204
        } else {
            code = request.value(forHTTPHeaderField: "Cookie") == "tm_admin=value2" ? 200 : 401
        }
        let response = HTTPURLResponse(url: url, statusCode: code, httpVersion: nil, headerFields: headers)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        if code == 200 { client?.urlProtocol(self, didLoad: Data("ok".utf8)) }
        client?.urlProtocolDidFinishLoading(self)
    }
}
