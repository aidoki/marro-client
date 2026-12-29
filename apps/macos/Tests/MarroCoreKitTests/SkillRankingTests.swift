import Foundation
import Testing
@testable import MarroCoreKit

private func skillsHTML(_ strings: String...) throws -> Data {
    let scripts = try strings.map { chunk in
        let data = try JSONSerialization.data(withJSONObject: [1, chunk])
        return "<script nonce='x'>self.__next_f.push(\(String(decoding: data, as: UTF8.self)))</script>"
    }
    return Data(scripts.joined().utf8)
}

@Test func rankingPreservesRankAndSearchesChunks() throws {
    let html = try skillsHTML(#"a:[{"initialSk"#,
        #"ills":[{"source":"team/repo","skillId":"first","name":"One ] \"","installs":15,"weeklyInstalls":[2,5]},"#,
        #"{"source":"owner","skillId":"next","name":"Other","installs":10,"change":-3}],"view":"hot"}]"#)
    let items = try SkillRanking.parse(html)
    #expect(items.count == 2)
    #expect(items.first?.url.absoluteString == "https://www.skills.sh/team/repo/first")
    #expect(items.filter { $0.matches("OWNER") }.first?.rank == 2)
    #expect(items.filter { $0.matches("NEXT") }.first?.change == -3)
    #expect(items.filter { $0.matches("One") }.first?.installs == 15)
}

@Test func rankingRejectsBrokenAndUnsafeData() throws {
    for invalid in ["", "[]", "[1", #"[{"source":"../x","skillId":"id","name":"name","installs":1}]"#,
                    #"[{"source":"owner/repo","skillId":"id","name":"name","installs":-1}]"#] {
        let data = try skillsHTML("\"initialSkills\":" + invalid)
        #expect(throws: (any Error).self) { try SkillRanking.parse(data) }
    }
}
