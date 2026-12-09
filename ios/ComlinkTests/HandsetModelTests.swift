import XCTest
@testable import Comlink

@MainActor final class HandsetModelTests: XCTestCase {
    func testRingRequiresAcceptanceAndClosedClearsText() {
        let model = HandsetModel()
        model.receive(HandsetEvent(type: "ring", call: "one", peer: "peer", text: nil))
        XCTAssertTrue(model.incoming)
        XCTAssertFalse(model.accepted)
        model.receive(HandsetEvent(type: "answer", call: "one", peer: "peer", text: nil))
        model.receive(HandsetEvent(type: "say", call: "other", peer: "peer", text: "wrong call"))
        XCTAssertTrue(model.messages.isEmpty)
        model.receive(HandsetEvent(type: "say", call: "one", peer: "peer", text: "hello"))
        XCTAssertEqual(model.messages.count, 1)
        model.receive(HandsetEvent(type: "hangup", call: "one", peer: "peer", text: nil))
        XCTAssertTrue(model.messages.isEmpty)
        XCTAssertNil(model.call)
    }
    func testFastAuthenticatedReplyDuringAnswerCompletion() {
        let model = HandsetModel()
        model.receive(HandsetEvent(type: "ring", call: "one", peer: "peer", text: nil))
        // The native API has already checked trust, accepted state and ciphertext.
        model.receive(HandsetEvent(type: "say", call: "one", peer: "peer", text: "fast reply"))
        XCTAssertEqual(model.messages.first?.text, "fast reply")
        XCTAssertTrue(model.accepted)
    }
    func testDisconnectErasesConversation() {
        let model = HandsetModel()
        model.receive(HandsetEvent(type: "answer", call: "one", peer: "peer", text: nil))
        model.receive(HandsetEvent(type: "say", call: "one", peer: "peer", text: "hello"))
        model.disconnect()
        XCTAssertTrue(model.messages.isEmpty)
        XCTAssertTrue(model.actionCards.isEmpty)
        XCTAssertFalse(model.accepted)
        XCTAssertFalse(model.connected)
    }
    func testActionCardDecodeCallIsolationAndClear() throws {
        let raw = """
        {"type":"action_card","call":"one","peer":"peer","action_card":{"schema":"comlink.action_card/v1","id":"esc-1","kind":"pending_permission","swarm_id":"swm-1","task_name":"t10","title":"Approve diff","summary":"Ready for review","actions":[{"id":"approve","label":"Approve","style":"primary"},{"id":"deny","label":"Deny","style":"destructive"}],"nonce":"n-1"}}
        """
        let event = try JSONDecoder().decode(HandsetEvent.self, from: Data(raw.utf8))
        let model = HandsetModel()
        model.receive(HandsetEvent(type: "answer", call: "one", peer: "peer"))
        model.receive(HandsetEvent(type: "action_card", call: "other", peer: "peer", action_card: event.action_card))
        XCTAssertTrue(model.actionCards.isEmpty)
        model.receive(event)
        XCTAssertEqual(model.actionCards.count, 1)
        XCTAssertEqual(model.actionCards.first?.id, "esc-1")
        XCTAssertEqual(model.actionCards.first?.actions.count, 2)
        model.receive(HandsetEvent(type: "hangup", call: "one", peer: "peer"))
        XCTAssertTrue(model.actionCards.isEmpty)
        XCTAssertNil(model.call)
    }
}
