// retrospectrum-notifier posts one desktop notification to the macOS
// Notification Center and exits. For the recipient "notification",
// retrospectrumd runs this program instead of osascript, because
// notifications posted with osascript appear under the name and icon of
// Script Editor. macOS displays the notifications of this program under the
// name of RetrospectrumNotifier.app, the bundle in which the program runs.
//
//   retrospectrum-notifier --title TITLE --text TEXT   shows a notification
//   retrospectrum-notifier --check                     prints whether notifications are allowed
//
// macOS displays a request to allow notifications from Retrospectrum
// before the first notification. The user can change this decision later
// in System Settings > Notifications > Retrospectrum.

import Foundation
import UserNotifications

let exitSuccess: Int32 = 0
let exitFailure: Int32 = 1
let exitUsage: Int32 = 2
let usage = "usage: retrospectrum-notifier --title TITLE --text TEXT | --check"

// The daemon kills a delivery program after 60 seconds. This program stops
// waiting after 30 seconds, so that its own error message is recorded in
// the event log.
let answerTimeoutSeconds = 30.0

func printError(_ message: String) {
    FileHandle.standardError.write(("retrospectrum-notifier: " + message + "\n").data(using: .utf8)!)
}

// value returns the argument after the flag, or nil.
func value(after flag: String, in arguments: [String]) -> String? {
    guard let flagIndex = arguments.firstIndex(of: flag), flagIndex + 1 < arguments.count else {
        return nil
    }
    return arguments[flagIndex + 1]
}

// waitForAnswer waits until the notification center has called the
// completion handler. It prints an error and returns false when the
// handler was not called within answerTimeoutSeconds.
func waitForAnswer(_ answered: DispatchSemaphore, about what: String) -> Bool {
    if answered.wait(timeout: .now() + answerTimeoutSeconds) == .timedOut {
        printError("the notification center did not respond within \(Int(answerTimeoutSeconds)) s while \(what)")
        return false
    }
    return true
}

func describe(_ status: UNAuthorizationStatus) -> String {
    switch status {
    case .authorized: return "allowed"
    case .provisional: return "allowed quietly (provisional)"
    case .denied: return "denied (allow them in System Settings > Notifications > Retrospectrum)"
    case .notDetermined: return "not decided yet (macOS asks for permission at the first notification)"
    default: return "unknown (\(status.rawValue))"
    }
}

// check prints whether notifications are allowed, without requesting
// permission.
func check(_ center: UNUserNotificationCenter) -> Int32 {
    let answered = DispatchSemaphore(value: 0)
    var authorizationStatus = UNAuthorizationStatus.notDetermined
    center.getNotificationSettings { settings in
        authorizationStatus = settings.authorizationStatus
        answered.signal()
    }
    guard waitForAnswer(answered, about: "reading the settings") else {
        return exitFailure
    }
    print("notifications from Retrospectrum are " + describe(authorizationStatus))
    if authorizationStatus == .denied {
        return exitFailure
    }
    return exitSuccess
}

// show requests permission when the user has not decided yet. Then it
// posts the notification.
func show(_ center: UNUserNotificationCenter, title: String, text: String) -> Int32 {
    let answered = DispatchSemaphore(value: 0)
    var failure: String?
    center.requestAuthorization(options: [.alert, .sound]) { granted, error in
        if let error = error {
            failure = "notifications are not allowed: \(error.localizedDescription)"
            answered.signal()
            return
        }
        if !granted {
            failure = "notifications are denied (allow them in System Settings > Notifications > Retrospectrum)"
            answered.signal()
            return
        }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = text
        content.sound = .default
        let request = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        center.add(request) { error in
            if let error = error {
                failure = "the notification was not shown: \(error.localizedDescription)"
            }
            answered.signal()
        }
    }
    guard waitForAnswer(answered, about: "showing the notification") else {
        return exitFailure
    }
    if let failure = failure {
        printError(failure)
        return exitFailure
    }
    return exitSuccess
}

func run(_ arguments: [String]) -> Int32 {
    // macOS starts the app without arguments when a user clicks one of the
    // app's notifications. In that case, the program exits without showing
    // anything.
    if arguments.isEmpty {
        return exitSuccess
    }
    let center = UNUserNotificationCenter.current()
    if arguments == ["--check"] {
        return check(center)
    }
    guard let title = value(after: "--title", in: arguments), let text = value(after: "--text", in: arguments) else {
        printError(usage)
        return exitUsage
    }
    return show(center, title: title, text: text)
}

exit(run(Array(CommandLine.arguments.dropFirst())))
