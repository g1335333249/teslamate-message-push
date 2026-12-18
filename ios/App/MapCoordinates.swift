import MapKit

/// The mobile API returns WGS-84 [latitude, longitude], including the
/// navigation path. Only project when drawing on a mainland base map.
struct MapCoordinates {
    static let preference = "mainlandMapCorrection"
    static let defaultCorrection = TimeZone.current.identifier == "Asia/Shanghai"
        || Locale.current.region?.identifier == "CN"

    let correct: Bool

    func point(_ pair: [Double]) -> CLLocationCoordinate2D? {
        guard pair.count == 2 else { return nil }
        let raw = CLLocationCoordinate2D(latitude: pair[0], longitude: pair[1])
        guard CLLocationCoordinate2DIsValid(raw) else { return nil }
        guard correct, Self.inCoverage(raw) else { return raw }
        return Self.gcj02(raw)
    }

    private static func inCoverage(_ p: CLLocationCoordinate2D) -> Bool {
        let lat = p.latitude, lon = p.longitude
        guard (18...53.55).contains(lat), (73.5...135.05).contains(lon) else { return false }
        // Exclude nearby regions that use the unshifted map.
        if lat < 26 && lon > 119.3 { return false }
        if (21.9...22.52).contains(lat) && (113.82...114.45).contains(lon) { return false }
        if (22.1...22.22).contains(lat) && (113.53...113.6).contains(lon) { return false }
        if lat < 21 && !(108.5...111.3).contains(lon) { return false }
        if lat < 40 && lon > 124.3 { return false }
        return true
    }

    // Same WGS-84 to GCJ-02 transform as the Go map renderer.
    // Adapted from qichengzx/coordtransform (see CoordTransformLicense.txt).
    private static func gcj02(_ raw: CLLocationCoordinate2D) -> CLLocationCoordinate2D {
        let x = raw.longitude - 105, y = raw.latitude - 35
        let px = x * .pi, py = y * .pi
        let base = 20 * (sin(6 * px) + sin(2 * px))
        let root = sqrt(abs(x))
        var north = -100 + 2*x + 3*y + 0.2*y*y + 0.1*x*y + 0.2*root
        var east = 300 + x + 2*y + 0.1*x*x + 0.1*x*y + 0.1*root
        let latWave = 20*sin(py) + 40*sin(py/3) + 160*sin(py/12) + 320*sin(py/30)
        let lonWave = 20*sin(px) + 40*sin(px/3) + 150*sin(px/12) + 300*sin(px/30)
        north += (base + latWave) * 2 / 3
        east += (base + lonWave) * 2 / 3

        let radius = 6378245.0, eccentricity = 0.006693421622965943
        let radians = raw.latitude * .pi / 180
        let factor = 1 - eccentricity * sin(radians) * sin(radians)
        let scale = 180 * sqrt(factor) / (radius * .pi)
        return CLLocationCoordinate2D(
            latitude: raw.latitude + north * scale * factor / (1 - eccentricity),
            longitude: raw.longitude + east * scale / cos(radians)
        )
    }
}
