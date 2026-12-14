// External macOS AX client for the ADR-031 trial.
import ApplicationServices
import Foundation

func attribute(_ element: AXUIElement, _ name: String) -> CFTypeRef? {
    var value: CFTypeRef?
    let result = AXUIElementCopyAttributeValue(element, name as CFString, &value)
    return result == .success ? value : nil
}

func elements(_ element: AXUIElement, _ name: String) -> [AXUIElement] {
    attribute(element, name) as? [AXUIElement] ?? []
}

func element(_ parent: AXUIElement, _ name: String) -> AXUIElement? {
    guard let value = attribute(parent, name), CFGetTypeID(value) == AXUIElementGetTypeID() else { return nil }
    return (value as! AXUIElement)
}

func names(_ element: AXUIElement) -> [String] {
    ["AXTitle", "AXDescription", "AXLabel"].compactMap { attribute(element, $0) as? String }
}

func find(_ element: AXUIElement, named name: String, includeValue: Bool = false, depth: Int = 0) -> AXUIElement? {
    guard depth < 40 else { return nil }
    if names(element).contains(name) || (includeValue && (attribute(element, "AXValue") as? String) == name) {
        return element
    }
    for child in elements(element, "AXChildren") {
        if let match = find(child, named: name, includeValue: includeValue, depth: depth + 1) { return match }
    }
    return nil
}

func findRole(_ element: AXUIElement, role: String, named name: String, depth: Int = 0) -> AXUIElement? {
    guard depth < 40 else { return nil }
    if (attribute(element, "AXRole") as? String) == role && names(element).contains(name) {
        return element
    }
    for child in elements(element, "AXChildren") {
        if let match = findRole(child, role: role, named: name, depth: depth + 1) { return match }
    }
    return nil
}

func parameter(_ element: AXUIElement, _ name: String, _ argument: CFTypeRef) -> CFTypeRef? {
    var value: CFTypeRef?
    let result = AXUIElementCopyParameterizedAttributeValue(element, name as CFString, argument, &value)
    return result == .success ? value : nil
}

func jsonValue(_ value: CFTypeRef?, origin: CGPoint = .zero) -> Any? {
    guard let value else { return nil }
    if CFGetTypeID(value) == AXValueGetTypeID() {
        let ax = value as! AXValue
        switch AXValueGetType(ax) {
        case .cgPoint:
            var p = CGPoint.zero
            guard AXValueGetValue(ax, .cgPoint, &p) else { return nil }
            return [p.x, p.y]
        case .cgSize:
            var s = CGSize.zero
            guard AXValueGetValue(ax, .cgSize, &s) else { return nil }
            return [s.width, s.height]
        case .cgRect:
            var r = CGRect.zero
            guard AXValueGetValue(ax, .cgRect, &r) else { return nil }
            return [r.minX - origin.x, r.minY - origin.y, r.width, r.height]
        case .cfRange:
            var r = CFRange()
            guard AXValueGetValue(ax, .cfRange, &r) else { return nil }
            return [r.location, r.length]
        default:
            return nil
        }
    }
    if let string = value as? String { return string }
    if let number = value as? NSNumber { return number }
    return nil
}

func capture(_ root: AXUIElement, _ app: AXUIElement, actions: [String: Int] = [:]) -> [String: Any] {
    let p = jsonValue(attribute(root, "AXPosition")) as? [CGFloat] ?? [0, 0]
    let origin = CGPoint(x: p[0], y: p[1])
    let focused = element(app, "AXFocusedUIElement")
    func visit(_ node: AXUIElement, ancestors: [AXUIElement]) -> [String: Any] {
        var result: [String: Any] = [:]
        for key in ["AXRole", "AXSubrole", "AXTitle", "AXDescription", "AXHelp", "AXValue",
                    "AXEnabled", "AXSelected", "AXFocused", "AXExpanded", "AXPlaceholderValue",
                    "AXIndex", "AXRowCount"] {
            result[key] = jsonValue(attribute(node, key))
        }
        if let position = jsonValue(attribute(node, "AXPosition")) as? [CGFloat],
           let size = jsonValue(attribute(node, "AXSize")) as? [CGFloat] {
            result["Bounds"] = [position[0] - origin.x, position[1] - origin.y, size[0], size[1]]
        }
        if let focused, CFEqual(focused, node) { result["ApplicationFocus"] = true }
        if let role = result["AXRole"] as? String, ["AXTextField", "AXTextArea", "AXComboBox"].contains(role) {
            for key in ["AXSelectedText", "AXSelectedTextRange", "AXVisibleCharacterRange", "AXNumberOfCharacters"] {
                result[key] = jsonValue(attribute(node, key))
            }
            var settable = DarwinBoolean(false)
            if AXUIElementIsAttributeSettable(node, "AXSelectedTextRange" as CFString, &settable) == .success {
                result["AXSelectedTextRangeSettable"] = settable.boolValue
            }
            let firstLine = parameter(node, "AXRangeForLine", NSNumber(value: 0))
            if let firstLine {
                result["AXRangeForLine(0)"] = jsonValue(firstLine)
                result["AXStringForRange"] = jsonValue(parameter(node, "AXStringForRange", firstLine))
                result["AXBoundsForRange"] = jsonValue(parameter(node, "AXBoundsForRange", firstLine), origin: origin)
            }
        }
        let path = ancestors + [node]
        if path.count < 40 {
            let children = elements(node, "AXChildren").filter { child in !path.contains { CFEqual($0, child) } }
            if !children.isEmpty { result["Children"] = children.map { visit($0, ancestors: path) } }
        }
        return result
    }
    var result = ["Window": visit(root, ancestors: [])]
    if let focused {
        result["FocusedElement"] = ["role": attribute(focused, "AXRole") as? String ?? "", "names": names(focused)]
    }
    if !actions.isEmpty { result["ProbeActions"] = actions }
    return result
}

func waitFor<T>(_ seconds: Double = 5, _ query: () -> T?) -> T? {
    let deadline = Date().addingTimeInterval(seconds)
    repeat {
        if let value = query() { return value }
        Thread.sleep(forTimeInterval: 0.05)
    } while Date() < deadline
    return nil
}

func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data((message + "\n").utf8))
    exit(1)
}

func writeJSON(_ object: [String: Any], to path: String? = nil) throws {
    var data = try JSONSerialization.data(withJSONObject: object, options: [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes])
    data.append(0x0a)
    if let path { try data.write(to: URL(fileURLWithPath: path)) } else { FileHandle.standardOutput.write(data) }
}

func watch(_ pid: pid_t, _ app: AXUIElement, seconds: Double) {
    var observer: AXObserver?
    let status = AXObserverCreate(pid, { _, node, name, _ in
        var event: [String: Any] = ["time": Date().timeIntervalSince1970, "notification": name as String, "names": names(node)]
        event["role"] = jsonValue(attribute(node, "AXRole"))
        event["range"] = jsonValue(attribute(node, "AXSelectedTextRange"))
        if var data = try? JSONSerialization.data(withJSONObject: event, options: [.sortedKeys]) {
            data.append(0x0a)
            FileHandle.standardOutput.write(data)
        }
    }, &observer)
    guard status == .success, let observer else { fail("AXObserverCreate failed (\(status.rawValue)).") }
    for name in ["AXFocusedUIElementChanged", "AXSelectedTextChanged", "AXValueChanged"] {
        let status = AXObserverAddNotification(observer, app, name as CFString, nil)
        if status != .success { FileHandle.standardError.write(Data(("Could not subscribe to \(name): \(status.rawValue)\n").utf8)) }
    }
    CFRunLoopAddSource(CFRunLoopGetCurrent(), AXObserverGetRunLoopSource(observer), .defaultMode)
    CFRunLoopRunInMode(.defaultMode, seconds, false)
}

let args = CommandLine.arguments
guard args.count >= 3, let pid = pid_t(args[2]), pid > 0,
      ["capture", "gallery", "watch"].contains(args[1]) else {
    fail("Usage: mac-ax-snapshot capture PID | gallery PID OUTPUT_PREFIX | watch PID SECONDS")
}
guard AXIsProcessTrusted() else {
    fail("The AX client needs Accessibility permission in System Settings → Privacy & Security → Accessibility.")
}
let app = AXUIElementCreateApplication(pid)
AXUIElementSetMessagingTimeout(app, 1)
if args[1] == "watch" {
    guard args.count == 4, let seconds = Double(args[3]), seconds > 0 else { fail("Supply a positive watch duration.") }
    watch(pid, app, seconds: seconds)
    exit(0)
}
guard let window = waitFor(5, { elements(app, "AXWindows").first }) else {
    fail("The external AX client could not obtain the application's window. Confirm it is running in this login session.")
}
if args[1] == "capture" {
    try writeJSON(capture(window, app))
} else {
    guard args.count == 4 else { fail("Supply the gallery output prefix.") }
    guard let controlsBtn = waitFor(5, { find(window, named: "Controls") }) else { fail("The gallery sidebar is missing Controls.") }
    let controlsPress = AXUIElementPerformAction(controlsBtn, "AXPress" as CFString)
    guard controlsPress == .success else { fail("Could not open Controls via AXPress (\(controlsPress.rawValue)).") }
    guard let disclosureBtn = waitFor(5, { find(window, named: "More details") }) else {
        fail("Opened Controls but could not find More details disclosure button.")
    }
    try writeJSON(capture(window, app, actions: ["controlsPress": Int(controlsPress.rawValue)]), to: "\(args[3])-controls-collapsed.json")
    let expandPress = AXUIElementPerformAction(disclosureBtn, "AXPress" as CFString)
    guard expandPress == .success else { fail("Could not expand More details via AXPress (\(expandPress.rawValue)).") }
    guard waitFor(5, { find(window, named: "Collapsible section content appears when expanded.", includeValue: true) }) != nil else {
        fail("Pressed More details but expanded content did not appear in AX tree.")
    }
    try writeJSON(capture(window, app, actions: ["expandPress": Int(expandPress.rawValue)]), to: "\(args[3])-controls-expanded.json")
    if let openDisclosureBtn = find(window, named: "More details") {
        let collapsePress = AXUIElementPerformAction(openDisclosureBtn, "AXPress" as CFString)
        guard collapsePress == .success else { fail("Could not collapse More details via AXPress (\(collapsePress.rawValue)).") }
        guard waitFor(5, { find(window, named: "Collapsible section content appears when expanded.", includeValue: true) == nil ? true : nil }) != nil else {
            fail("Collapsed More details but expanded content stayed in AX tree.")
        }
    }
    guard let popTriggerBtn = waitFor(5, { findRole(window, role: "AXButton", named: "Quick filter") }) else {
        fail("Controls page is missing Quick filter trigger button.")
    }
    let popOpenPress = AXUIElementPerformAction(popTriggerBtn, "AXPress" as CFString)
    guard popOpenPress == .success else { fail("Could not open Quick filter popover via AXPress (\(popOpenPress.rawValue)).") }
    guard waitFor(5, { find(window, named: "Only active") }) != nil else {
        fail("Pressed Quick filter but popover checkbox Only active did not appear in AX tree.")
    }
    try writeJSON(capture(window, app, actions: ["popOpenPress": Int(popOpenPress.rawValue)]), to: "\(args[3])-controls-popover-open.json")
    if let openPopTriggerBtn = findRole(window, role: "AXButton", named: "Quick filter") {
        let popClosePress = AXUIElementPerformAction(openPopTriggerBtn, "AXPress" as CFString)
        guard popClosePress == .success else { fail("Could not close Quick filter popover via AXPress (\(popClosePress.rawValue)).") }
        guard waitFor(5, { find(window, named: "Only active") == nil ? true : nil }) != nil else {
            fail("Closed Quick filter popover but Only active stayed in AX tree.")
        }
    }

    for (page, key, fieldName) in [("Forms & inputs", "forms", "Name"), ("Collections", "collections", "Note for budget.xlsx")] {
        guard let button = waitFor(5, { find(window, named: page) }) else { fail("The gallery sidebar is missing \(page).") }
        let press = AXUIElementPerformAction(button, "AXPress" as CFString)
        guard press == .success else { fail("Could not open \(page) via AXPress (\(press.rawValue)).") }
        guard let field = waitFor(5, { find(window, named: fieldName) }) else { fail("Opened \(page) but could not find \(fieldName).") }
        let focus = AXUIElementSetAttributeValue(field, "AXFocused" as CFString, kCFBooleanTrue)
        _ = waitFor(1) { element(app, "AXFocusedUIElement").flatMap { CFEqual($0, field) ? $0 : nil } }
        let value = AXUIElementSetAttributeValue(field, "AXValue" as CFString, "AX sample: café 👩‍💻" as CFString)
        _ = waitFor(1) { attribute(field, "AXValue") as? String == "AX sample: café 👩‍💻" ? true : nil }
        var range = CFRange(location: 0, length: 2)
        let selection = AXUIElementSetAttributeValue(field, "AXSelectedTextRange" as CFString, AXValueCreate(.cfRange, &range)!)
        _ = waitFor(1) { (jsonValue(attribute(field, "AXSelectedTextRange")) as? [Int]) == [0, 2] ? true : nil }
        try writeJSON(capture(window, app, actions: [
            "press": Int(press.rawValue), "focus": Int(focus.rawValue), "value": Int(value.rawValue), "selection": Int(selection.rawValue)
        ]), to: "\(args[3])-\(key).json")
    }
    guard let listBtn = waitFor(5, { find(window, named: "Virtual list") }) else { fail("The gallery sidebar is missing Virtual list.") }
    let listPress = AXUIElementPerformAction(listBtn, "AXPress" as CFString)
    guard listPress == .success else { fail("Could not open Virtual list via AXPress (\(listPress.rawValue)).") }
    guard waitFor(5, { find(window, named: "ERROR") }) != nil else { fail("Opened Virtual list but could not find ERROR section header.") }
    try writeJSON(capture(window, app, actions: ["press": Int(listPress.rawValue)]), to: "\(args[3])-list.json")
}
