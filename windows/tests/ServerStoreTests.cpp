// Offline tests. Build from this directory in an x64 Native Tools prompt:
// cl /nologo /std:c++17 /W4 /WX /EHsc /MT /utf-8 /DWIN32_LEAN_AND_MEAN /DNOMINMAX /DUNICODE /D_UNICODE /D_WIN32_WINNT=0x0A00 ServerStoreTests.cpp
#include <windows.h>
#include <winhttp.h>
#include "../ServerStore.h"
#include <cstdio>
#include <stdexcept>

namespace {
using namespace harmony;
using std::wstring;
using std::wstring_view;
using std::string;

int checks = 0;
void require(bool ok, int line) {
    ++checks;
    if (!ok) {
        std::fprintf(stderr, "Failed check on line %d\n", line);
        throw std::runtime_error("test failure");
    }
}
#define EXPECT(condition) require((condition), __LINE__)

void accepted(wstring_view input, wstring_view expected, wstring_view hash = {}) {
    wstring origin, fragment, error;
    if (!parseServer(input, origin, fragment, error) || origin != expected || fragment != hash) {
        std::fwprintf(stderr, L"Rejected or misread input: %.*ls\n", static_cast<int>(input.size()), input.data());
        throw std::runtime_error("normalization failed");
    }
    EXPECT(error.empty());
    // Also verify in-place normalization and clearing an old fragment.
    EXPECT(parseServer(origin, origin, fragment, error));
    EXPECT(origin == expected && fragment.empty() && error.empty());
}

void rejected(wstring_view input) {
    wstring origin = L"old", fragment = L"#join", error;
    if (parseServer(input, origin, fragment, error)) {
        std::fwprintf(stderr, L"Unexpectedly accepted: %.*ls\n", static_cast<int>(input.size()), input.data());
        throw std::runtime_error("invalid address");
    }
    EXPECT(origin.empty() && fragment.empty() && !error.empty() && error.size() <= 100);
}

void addresses() {
    accepted(L"  CHAT.Example.ORG  ", L"https://chat.example.org");
    accepted(L"HTTPS://Chat.Example.org:443/", L"https://chat.example.org");
    accepted(L"chat.example.org:00080/#join", L"https://chat.example.org:80", L"#join");
    accepted(L"chat.example.org:65535", L"https://chat.example.org:65535");
    accepted(L"chat.example.org:1", L"https://chat.example.org:1");
    accepted(L"https://127.0.0.1:9394", L"https://127.0.0.1:9394");
    accepted(L"http://127.0.0.1:9394/", L"http://127.0.0.1:9394");
    accepted(L"http://127.0.0.1:9394/#join", L"http://127.0.0.1:9394", L"#join");
    accepted(L"192.0.2.123:1234", L"https://192.0.2.123:1234");
    accepted(L"https://[2001:0DB8:0:0:0:0:0:0007]:9443/", L"https://[2001:db8::7]:9443");
    accepted(L"[::1]:443", L"https://[::1]");
    accepted(L"[2001:db8:0:1:2:3:4:5]", L"https://[2001:db8:0:1:2:3:4:5]");
    accepted(L"[2001:db8:0:0:1:0:0:2]", L"https://[2001:db8::1:0:0:2]");
    accepted(L"XN--BCHER-KVA.Example.org", L"https://xn--bcher-kva.example.org");
    accepted(L"XN--E1AFMKFD.XN--P1AI", L"https://xn--e1afmkfd.xn--p1ai");
    accepted(L"room-on-lan", L"https://room-on-lan");
    const wstring link = L"#invite=" + wstring(64, L'A');
    accepted(L"example.org/" + link, L"https://example.org", L"#invite=" + wstring(64, L'a'));
    const wstring label(63, L'a');
    const auto maximum = label + L"." + label + L"." + label + L"." + wstring(61, L'b');
    accepted(maximum, L"https://" + maximum);
    rejected(maximum + L"x");
    rejected(label + L"a.example.org");
    rejected(L"example.org/" + link.substr(0, link.size() - 1));
    rejected(L"example.org/" + link + L"0");
    rejected(L"example.org/" + link + L"?extra");
    rejected(wstring(L"example.org") + wchar_t(0) + L".invalid");
    rejected(wstring(513, L' ') + L"example.org");
    for (auto input : {
        L"", L" ", L"\tchat.example.org", L"chat.example.org\n", L"https://", L"//chat.example.org",
        L"ftp://chat.example.org", L"javascript:alert(1)", L"file:///C:/test", L"https:///chat.example.org",
        L"http://chat.example.org", L"http://localhost:9394", L"http://127.0.0.1", L"http://127.0.0.1:9395",
        L"http://127.0.0.1:9394.example.org", L"http://[::1]:9394", L"http://127.0.0.1:9394//",
        L"user@example.org", L"https://user:pass@example.org", L"https://example.org@localhost:443/",
        L"https://example.org?x", L"https://example.org/?", L"https://example.org/path", L"https://example.org//",
        L"example.org/../", L"example.org\\example.net", L"example%2eorg", L"%65xample.org", L"ex ample.org",
        L"example.org/#", L"example.org/#Join", L"example.org/#join#join", L"example.org/#join/",
        L"example.org/#invite=", L"example.org/#invite=bad", L"example.org:/", L"example.org:0",
        L"example.org:65536", L"example.org:000443", L"example.org:+443", L"example.org:443:443",
        L"example.org.", L".example.org", L"example..org", L"-example.org", L"example-.org",
        L"a_b.example.org", L"bücher.example.org", L"xn--.example.org", L"xn--a.example.org",
        L"example.123", L"example.0x", L"example.0x12", L"127.1", L"127.0.1", L"127.0.0.01", L"0127.0.0.1",
        L"256.0.0.1", L"2130706433", L"0x7f.0.0.1", L"0x7f000001", L"1.2.3.4.5",
        L"::1", L"[::1", L"[]", L"[::1]evil", L"[::1]:", L"[::1]:0", L"[::1]@example.org",
        L"[192.0.2.1]", L"[::ffff:192.0.2.1]", L"[::ffff:c000:201]", L"[fe80::1%25zone]", L"[foo]", L"[2001:::1]",
        L"[1:2:3:4:5:6:7:8:9]", L"[1:2:3:4:5:6:7:00000]", L"[::1]#unexpected"
    }) rejected(input);
}

void labelsAndIds() {
    wstring name, error;
    EXPECT(serverName(L" \u3000Déjà vu · 友達 🎧   ", name, error));
    EXPECT(name == L"Déjà vu · 友達 🎧" && error.empty());
    EXPECT(serverName(L"مجتمع الأصدقاء", name, error));
    EXPECT(serverName(L"Family 👨‍👧‍👦", name, error));
    EXPECT(serverName(wstring(46, L'a') + L"🎧", name, error) && name.size() == 48);
    EXPECT(!serverName(wstring(47, L'a') + L"🎧", name, error));
    EXPECT(!serverName(wstring(1, static_cast<wchar_t>(0xd800)), name, error));
    EXPECT(!serverName(wstring(L"abc") + wchar_t(0), name, error));
    for (auto label : {L"", L" \u00a0 ", L"A\tB", L"A\nB", L"A\rB", L"A\u202eB", L"A\u2066B",
                       L"A\u200fB", L"A\u061cB", L"A\u2028B", L"A\u200bB", L"\u200d", L"\ufe0f\u200c",
                       L"A\ufff9B", L"#invite=partial"}) {
        EXPECT(!serverName(label, name, error));
        EXPECT(name.empty() && !error.empty() && error.size() <= 100);
    }
    // Golden values from the Windows build's ASCII SHA-256 implementation.
    EXPECT(serverId(L"https://chat.example.org") == L"fa55e5e1e2a8c1a4a0551a16bb0596ee");
    EXPECT(serverId(L"http://127.0.0.1:9394") == L"0fe9733cefd136f59a36ee63660d5fdb");
    EXPECT(serverId(L"https://[2001:db8::7]:9443") == L"c09e0cddb5b8e56c4a011769536d80a4");
    EXPECT(serverId(L"https://xn--bcher-kva.example.org") == L"ccb6c4f9ed1f6d0a83967ac1301a1ff7");
    EXPECT(serverId(L"https://chat.example.org/#join").empty());
    EXPECT(serverId(L"").empty());
}

struct Scratch {
    const wstring dir = L"ServerStoreTest-" + std::to_wstring(GetCurrentProcessId()) +
                        L"-" + std::to_wstring(GetTickCount64());
    const wstring file = dir + L"\\一覧.txt";
    Scratch() { EXPECT(CreateDirectoryW(dir.c_str(), nullptr)); }
    ~Scratch() {
        DeleteFileW(file.c_str());
        RemoveDirectoryW(dir.c_str());
    }
    void replace(const string& bytes) const {
        store::File handle(CreateFileW(file.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_ALWAYS, 0, nullptr));
        EXPECT(handle.handle != INVALID_HANDLE_VALUE);
        DWORD written = 0;
        EXPECT(WriteFile(handle.handle, bytes.data(), static_cast<DWORD>(bytes.size()), &written, nullptr));
        EXPECT(written == bytes.size());
    }
    string contents() const {
        store::File handle(CreateFileW(file.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING, 0, nullptr));
        EXPECT(handle.handle != INVALID_HANDLE_VALUE);
        string data(32769, 0);
        DWORD count = 0;
        EXPECT(ReadFile(handle.handle, data.data(), static_cast<DWORD>(data.size()), &count, nullptr));
        data.resize(count);
        return data;
    }
};

const Server home{L"Trusted default", L"https://home.example.org", true};
const Server other{L"Club · 音楽 🎧", L"https://chat.example.org:9443"};
const ServerList initial{{home}, home.origin};
const ServerList saved{{home, other}, other.origin};

bool sameList(const ServerList& left, const ServerList& right) {
    return left.selected == right.selected && left.entries.size() == right.entries.size() &&
        std::equal(left.entries.begin(), left.entries.end(), right.entries.begin(),
            [](const Server& a, const Server& b) {
                return a.origin == b.origin && a.name == b.name && a.pinned == b.pinned;
            });
}

void roundTrip() {
    Scratch scratch;
    ServerList list = initial;
    EXPECT(loadServers(scratch.file, list) && sameList(list, initial));
    EXPECT(saveServers(scratch.file, saved));
    const string original = scratch.contents();
    EXPECT(original.find("home.example.org") == string::npos);
    EXPECT(original.find("Trusted default") == string::npos);
    EXPECT(original.find("Club · 音楽 🎧") != string::npos);
    EXPECT(loadServers(scratch.file, list) && sameList(list, saved));
    EXPECT(loadServers(scratch.file, list) && sameList(list, saved));

    // An upgrade may pin a host that used to be user-defined. The old
    // custom label must never replace the newly compiled name.
    ServerList nowPinned = initial;
    nowPinned.entries.push_back(Server{L"Official", other.origin, true});
    EXPECT(loadServers(scratch.file, nowPinned));
    EXPECT(nowPinned.entries.size() == 2 && nowPinned.entries.back().pinned &&
           nowPinned.entries.back().name == L"Official" && nowPinned.selected == other.origin);

    // Hold the destination without FILE_SHARE_DELETE to force rename failure.
    // The original must remain byte-identical and the temporary must be gone.
    {
        store::File lock(CreateFileW(scratch.file.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr,
                                    OPEN_EXISTING, 0, nullptr));
        EXPECT(lock.handle != INVALID_HANDLE_VALUE);
        EXPECT(!saveServers(scratch.file, initial));
        EXPECT(scratch.contents() == original);
    }
    WIN32_FIND_DATAW entry{};
    const HANDLE stray = FindFirstFileW((scratch.file + L".tmp-*").c_str(), &entry);
    if (stray != INVALID_HANDLE_VALUE) FindClose(stray);
    EXPECT(stray == INVALID_HANDLE_VALUE);
    EXPECT(saveServers(scratch.file, initial));
    EXPECT(loadServers(scratch.file, list) && sameList(list, initial));
    EXPECT(saveServers(scratch.file, {}));
    ServerList blank;
    EXPECT(loadServers(scratch.file, blank) && blank.entries.empty() && blank.selected.empty());
    EXPECT(!saveServers(scratch.dir, initial));
    EXPECT(!loadServers(scratch.dir, list));
    EXPECT(!saveServers(scratch.file + L":stream", initial));
    EXPECT(!loadServers(scratch.file + wstring(1, 0) + L".txt", list));
}

void invalidWrites() {
    Scratch scratch;
    EXPECT(saveServers(scratch.file, saved));
    const auto original = scratch.contents();
    auto reject = [&](const ServerList& list) {
        EXPECT(!saveServers(scratch.file, list));
        EXPECT(scratch.contents() == original);
    };
    auto list = saved;
    list.entries.push_back(home);
    reject(list);
    list = saved;
    list.entries.push_back(Server{L"Duplicate", other.origin});
    reject(list);
    for (auto bad : {L"", L"https://unknown.example.org", L"https://home.example.org/#join"}) {
        list = saved;
        list.selected = bad;
        reject(list);
    }
    for (auto bad : {L"", L" leading", L"tab\tcharacter", L"new\nrow", L"hide\u202e", L"#INVITE=part"}) {
        list = saved;
        list.entries.back().name = bad;
        reject(list);
    }
    list = saved;
    list.entries.back().origin += L"/#invite=" + wstring(64, L'd');
    list.selected = list.entries.back().origin;
    reject(list);
    list = saved;
    list.entries.front().origin += L"/#join";
    reject(list);
    list = saved;
    list.entries.back().origin = L"HTTPS://CHAT.example.org:9443";
    list.selected = list.entries.back().origin;
    reject(list);
}

void invalidFiles() {
    Scratch scratch;
    const string prefix = "Harmony servers 1\nhttps://home.example.org\n";
    const string row = "https://chat.example.org\tRoom\n";
    auto reject = [&](const string& data) {
        scratch.replace(data);
        auto list = saved;
        EXPECT(!loadServers(scratch.file, list));
        EXPECT(sameList(list, saved));
    };
    reject("");
    reject("Harmony servers 9\nhttps://home.example.org\n");
    reject("Harmony servers 1\nhttps://unknown.example.org\n");
    reject("Harmony servers 1\nhttps://home.example.org/#invite=" + string(64, 'e') + "\n");
    reject(prefix + row + row);
    reject(prefix + row + "\n");
    reject(prefix + row + "https://bad.example.org\tTruncated");
    reject(prefix + row + "https://bad.example.org\tName\t1\n");
    reject(prefix + "https://bad.example.org\t\n");
    reject(prefix + "https://bad.example.org/#join\tRoom\n");
    reject(prefix + "https://bad.example.org/#invite=" + string(64, 'f') + "\tRoom\n");
    reject(prefix + "https://Name@example.org\tCredentials\n");
    reject(prefix + "http://bad.example.org\tPlaintext\n");
    reject(prefix + "https://EXAMPLE.org\tNoncanonical\n");
    reject(prefix + "https://bad.example.org\t" + string(49, 'x') + "\n");
    reject(prefix + "https://bad.example.org\t" + string(1, 0) + "\n");
    reject(prefix + "https://bad.example.org\t\xed\xa0\x80\n");
    reject(prefix + "https://bad.example.org\t\xc0\xaf\n");
    reject(prefix + "https://bad.example.org\t\u202eTitle\n");
    reject(string(32769, 'x'));
    ServerList full = initial;
    for (int i = 0; i < 63; ++i)
        full.entries.push_back(Server{wstring(48, L'星'), L"https://room-" + std::to_wstring(i) + L".example.org"});
    EXPECT(saveServers(scratch.file, full));
    ServerList loaded = initial;
    EXPECT(loadServers(scratch.file, loaded) && sameList(loaded, full));
    full.entries.push_back(other);
    EXPECT(!saveServers(scratch.file, full));
    reject(scratch.contents() + row);
}
} // namespace

int wmain() {
    try {
        addresses();
        labelsAndIds();
        roundTrip();
        invalidWrites();
        invalidFiles();
        std::printf("Passed %d server store checks.\n", checks);
    } catch (const std::exception&) {
        return 1;
    }
    return 0;
}
