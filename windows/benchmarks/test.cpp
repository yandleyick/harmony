// Offline assertions for counter.cpp. These tests never enumerate running apps.
#define wmain counterEntry
#include "counter.cpp"
#undef wmain
#include <cassert>

int main() {
    Root root{1,L"Fixture.exe"};
    Reading first{};
    first.tree.emplace(1, Member{1234, 4000000, 0, L"Fixture.exe"});
    first.tree.emplace(2, Member{1235, 1000000, 1, L"Helper.exe"});
    first.groups = {{L"Fixture.exe",1},{L"Helper.exe",1}};
    first.kernel = 1000000;
    first.user = 4000000;
    auto current = first;
    current.midpoint = first.midpoint + std::chrono::seconds(1);
    current.tree.at(1).cpu += 2500000;
    current.user += 2500000;
    current.compare(first);
    assert(current.flags.empty());
    auto serialize = [&](const Reading& sample) {
        std::ostringstream out;
        report(out,root,sample,&first,first.midpoint,16);
        return out.str();
    };
    // 250 ms over one second and 16 logical processors = 1.5625% of host.
    assert(serialize(current).find("\"cpuHostPct\":1.5625") != std::string::npos);
    auto reused = current;
    reused.tree.at(2).created = 9999;
    reused.compare(first);
    assert(reused.flags.count("pidReused") && reused.gone == 1 && reused.born == 1);
    assert(serialize(reused).find("\"cpuHostPct\":null") != std::string::npos);
    auto changed = current;
    changed.tree.erase(2);
    changed.tree.emplace(3, Member{1236,1000000,1,L"Helper.exe"});
    changed.compare(first);
    assert(changed.flags.count("membershipChanged") && changed.gone == 1 && changed.born == 1);
    auto regressed = current;
    regressed.tree.at(2).cpu = 0;
    regressed.compare(first);
    assert(regressed.flags.count("cpuRegressed"));
    Snapshot end;
    end.entries = {{1,{0,L"Fixture.exe"}},{2,{1,L"Helper.exe"}},{77,{0,L"Other.exe"}}};
    current.check(end);
    assert(current.flags.empty());
    end.entries[4] = {2,L"Helper.exe"};
    current.check(end);
    assert(current.flags.count("unmeasuredChild"));
    end.entries.erase(2);
    current.check(end);
    assert(current.flags.count("treeChangedDuringRead"));
    assert(quote(L"Test \x00e9.exe") == "\"Test \\u00e9.exe\"");
    assert(parseRoot(L"2",L"Fixture").image == root.image);
    std::cout << "Offline assertions passed.\n";
}
