import Foundation
import Network
import SelfrcCore

/// The Go core (controller/core, built by gomobile into SelfrcCore.xcframework).
/// Its calls block on the network, so callers run them on `queue`, never on
/// the main thread. Same rules as Android's MainActivity.
final class CoreHost {
    static let shared = CoreHost()

    let queue = DispatchQueue(label: "selfrc.core", qos: .userInitiated, attributes: .concurrent)

    private let startLock = NSLock()
    private var started = false
    private let ifLock = NSLock()
    private var ifName = ""
    private let monitor = NWPathMonitor()
    private var hostname = "rc-iphone"
    private let dir: URL

    private init() {
        let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        dir = support.appendingPathComponent("core", isDirectory: true)
    }

    /// Call on the main thread before start(): UIDevice belongs to the main actor.
    func setDeviceName(_ name: String) {
        startLock.lock()
        hostname = CoreHost.makeHostname(name)
        startLock.unlock()
    }

    /// Starts Tailscale once (Go's Start is idempotent too), then tells it
    /// which interface carries the default route right now.
    func start() throws {
        startLock.lock()
        defer { startLock.unlock() }
        if !started {
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            var d = dir
            var rv = URLResourceValues()
            rv.isExcludedFromBackup = true // the node key must never be restored onto another iPhone
            try? d.setResourceValues(rv)
            try check { CoreStart(dir.path, hostname, $0) }
            started = true
        }
        CoreNetworkChanged(currentInterface())
    }

    func state() -> String { CoreState() }

    func devices() throws -> String { try check { CoreDevices($0) } }

    /// Returns http://127.0.0.1:<port>/__selfrc_open?k=<key> for the console web view.
    func open(_ dns: String) throws -> String { try check { CoreOpen(dns, $0) } }

    /// Saves one phone's note and connect settings (JSON, see core.SavePrefs).
    func savePrefs(_ json: String) throws { try check { CoreSavePrefs(json, $0) } }

    /// After a suspension iOS may have reclaimed the proxy's listening socket.
    func closeProxies() { CoreCloseProxies() }

    /// Signs out, then comes straight back up on the login screen.
    func logout() throws {
        startLock.lock()
        var logoutError: Error?
        do { try check { CoreLogout($0) } } catch { logoutError = error }
        started = false
        startLock.unlock()
        try start()
        if let logoutError { throw logoutError }
    }

    /// Back from the background: let Tailscale rebind its sockets.
    func wake() { CoreNetworkChanged(currentInterface()) }

    /// iOS tells apps about Wi-Fi <-> cellular switches through NWPathMonitor;
    /// Tailscale's netmon has an entry point for exactly this (see core.NetworkChanged).
    func watchNetwork() {
        monitor.pathUpdateHandler = { [weak self] path in
            guard let self else { return }
            let name = path.status == .satisfied ? CoreHost.interfaceName(path) : ""
            self.ifLock.lock()
            self.ifName = name
            self.ifLock.unlock()
            CoreNetworkChanged(name)
        }
        monitor.start(queue: DispatchQueue(label: "selfrc.net"))
    }

    private func currentInterface() -> String {
        ifLock.lock()
        defer { ifLock.unlock() }
        return ifName
    }

    /// The real uplink, not a VPN's utun (the official Tailscale app may be on too).
    private static func interfaceName(_ path: NWPath) -> String {
        let real = path.availableInterfaces.first { [.wifi, .cellular, .wiredEthernet].contains($0.type) }
        return (real ?? path.availableInterfaces.first)?.name ?? ""
    }

    /// How this app shows up on the tailnet: "rc-" + device name. Never
    /// "selfrc-": that prefix marks a phone to control (core.DevicePrefix).
    static func makeHostname(_ name: String) -> String {
        var slug = name.lowercased().replacingOccurrences(of: "[^a-z0-9]+", with: "-", options: .regularExpression)
        slug = slug.trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        if slug.isEmpty { slug = "iphone" }
        return "rc-" + String(slug.prefix(40))
    }
}

/// gomobile exports Go's `(T, error)` as C functions taking an NSError** last.
@discardableResult
private func check<T>(_ body: (NSErrorPointer) -> T) throws -> T {
    var err: NSError?
    let value = body(&err)
    if let err { throw err }
    return value
}
