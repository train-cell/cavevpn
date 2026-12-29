// A program that uses Apple's own network library, as Safari and most apps do.
// It brings an IP stack of its own and can reach the network card by another way
// than ordinary sockets, so PF has to be tried with it as well.
//
//   apple HOST PORT tcp|udp SECONDS
//
// One connection for the whole time. Every answer is printed with its time, and so is
// what the library says about the way it takes.
import Foundation
import Network

let env = ProcessInfo.processInfo.environment
guard env["GITHUB_ACTIONS"] == "true", env["RUNNER_ENVIRONMENT"] == "github-hosted" else {
    FileHandle.standardError.write(Data("refused: this only runs on a hosted machine of GitHub that is thrown away afterwards\n".utf8))
    exit(3)
}
let args = CommandLine.arguments
guard args.count == 5, let port = NWEndpoint.Port(args[2]), let seconds = Double(args[4]) else {
    FileHandle.standardError.write(Data("usage: apple HOST PORT tcp|udp SECONDS\n".utf8))
    exit(2)
}
setvbuf(stdout, nil, _IOLBF, 0)
let tcp = args[3] == "tcp"
let connection = NWConnection(host: NWEndpoint.Host(args[1]), port: port, using: tcp ? .tcp : .udp)

func say(_ text: String) {
    print(Date().timeIntervalSince1970, text)
}

func receive() {
    connection.receive(minimumIncompleteLength: 1, maximumLength: 65536) { data, _, _, error in
        if let data, let text = String(data: data, encoding: .utf8) {
            // Without String the compiler takes this for a list of characters.
            say(text.split(whereSeparator: \.isNewline).last.map(String.init) ?? "")
        }
        if error == nil { DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) { receive() } }
    }
}

func ask() {
    connection.send(content: Data("?".utf8), completion: .contentProcessed { _ in })
    DispatchQueue.main.asyncAfter(deadline: .now() + 0.2) { ask() }
}

connection.stateUpdateHandler = { state in
    say("state \(state)")
    guard case .ready = state else { return }
    if let path = connection.currentPath {
        say("way \(path), from \(path.localEndpoint.map { "\($0)" } ?? "?")")
    }
    receive()
    if tcp {
        connection.send(content: Data("GET /drip HTTP/1.1\r\nHost: x\r\n\r\n".utf8), completion: .contentProcessed { _ in })
    } else {
        ask()
    }
}
connection.viabilityUpdateHandler = { say("works \($0)") }
connection.betterPathUpdateHandler = { say("a better way is there: \($0)") }
connection.start(queue: .main)
DispatchQueue.main.asyncAfter(deadline: .now() + seconds) { exit(0) }
dispatchMain()
