// Windows x64, C++17. All process handles have read-only, limited query access.
// Only executable basenames and aggregate measurements leave this process.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#define _WIN32_WINNT 0x0A00
#define NTDDI_VERSION NTDDI_WIN10_CU
#define PSAPI_VERSION 2
#include <windows.h>
#include <tlhelp32.h>
#include <psapi.h>
#include <algorithm>
#include <array>
#include <chrono>
#include <cmath>
#include <cstdint>
#include <iomanip>
#include <iostream>
#include <map>
#include <set>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

using Clock = std::chrono::steady_clock;
using Time = Clock::time_point;
using Ticks = std::uint64_t;
using Name = std::wstring;

struct Handle {
    HANDLE h;
    explicit Handle(HANDLE value) : h(value) {}
    Handle(const Handle&) = delete;
    ~Handle() { if (h && h != INVALID_HANDLE_VALUE) CloseHandle(h); }
};

double milliseconds(Time a, Time b) {
    return std::chrono::duration<double, std::milli>(b - a).count();
}
Ticks ticks(FILETIME t) {
    return (static_cast<Ticks>(t.dwHighDateTime) << 32) | t.dwLowDateTime;
}
Name basename(const Name& image) {
    return image.substr(image.find_last_of(L"\\/") + 1);
}
std::string quote(const Name& value) {
    std::ostringstream json;
    json << '"' << std::hex << std::setfill('0');
    for (wchar_t c : value) {
        if (c < 32 || c > 126 || c == '"' || c == '\\')
            json << "\\u" << std::setw(4) << static_cast<unsigned>(c);
        else json << static_cast<char>(c);
    }
    return json.str() + '"';
}

struct Entry {
    DWORD parent;
    Name image;
};
struct Snapshot {
    std::map<DWORD, Entry> entries;
    Ticks cutoff = 0;
    bool read() {
        FILETIME before{};
        GetSystemTimePreciseAsFileTime(&before);
        cutoff = ticks(before);
        Handle list(CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0));
        PROCESSENTRY32W p{sizeof(p)};
        if (list.h == INVALID_HANDLE_VALUE || !Process32FirstW(list.h, &p)) return false;
        do {
            if (!entries.emplace(p.th32ProcessID, Entry{p.th32ParentProcessID, basename(p.szExeFile)}).second)
                return false;
        } while (Process32NextW(list.h, &p));
        return GetLastError() == ERROR_NO_MORE_FILES;
    }
};

struct Member {
    Ticks created, cpu;
    DWORD parent;
    Name image;
};
struct Root {
    DWORD pid;
    Name image;
    Ticks created = 0;
};
struct Reading {
    Time midpoint{};
    std::map<DWORD, Member> tree;
    std::map<Name, size_t> groups;
    std::set<std::string> flags;
    Ticks privateWS = 0, committed = 0, workingSet = 0, kernel = 0, user = 0;
    size_t born = 0, gone = 0;
    bool rootLost = false;
    void flag(const char* reason) { flags.emplace(reason); }
    Ticks cpu() const { return kernel + user; }

    bool measure(DWORD pid, const Entry& entry, Ticks parentCreated, Ticks cutoff, Root& root) {
        Handle process(OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, FALSE, pid));
        FILETIME create{}, exit{}, k{}, u{};
        if (!process.h || !GetProcessTimes(process.h, &create, &exit, &k, &u)) {
            flag("queryFailed");
            return false;
        }
        const auto creation = ticks(create);
        if (!creation || creation > cutoff) {
            flag("identityChangedDuringSnapshot");
            return false;
        }
        if (creation < parentCreated) {
            flag("predatesParent");
            return false;
        }
        if (creation == parentCreated) flag("ambiguousParentTime");
        if (pid == root.pid) {
            if (root.created && root.created != creation) {
                flag("rootReplaced");
                return false;
            }
            root.created = creation;
        }
        PROCESS_MEMORY_COUNTERS_EX2 memory{};
        memory.cb = sizeof(memory);
        memory.PrivateWorkingSetSize = MAXSIZE_T;
        if (!GetProcessMemoryInfo(process.h, reinterpret_cast<PROCESS_MEMORY_COUNTERS*>(&memory),
                                  sizeof(memory)) || memory.cb != sizeof(memory) ||
            memory.PrivateWorkingSetSize > memory.WorkingSetSize) {
            flag("memoryUnavailable");
            return false;
        }
        DWORD code{};
        if (!GetExitCodeProcess(process.h, &code) || code != STILL_ACTIVE) {
            flag("exitedDuringRead");
            return false;
        }
        tree.emplace(pid, Member{creation, ticks(k) + ticks(u), entry.parent, entry.image});
        ++groups[entry.image];
        privateWS += memory.PrivateWorkingSetSize;
        committed += memory.PrivateUsage;
        workingSet += memory.WorkingSetSize;
        kernel += ticks(k);
        user += ticks(u);
        return true;
    }

    void read(const Snapshot& snap, Root& root, DWORD otherRoot) {
        const auto start = Clock::now();
        midpoint = start;
        const auto it = snap.entries.find(root.pid);
        if (it == snap.entries.end() || _wcsicmp(it->second.image.c_str(), root.image.c_str()) != 0) {
            rootLost = true;
            flag("rootMissingOrWrongName");
            return;
        }
        if (!measure(root.pid, it->second, 0, snap.cutoff, root)) {
            rootLost = true;
            return;
        }
        std::vector<DWORD> queue{root.pid};
        for (size_t i = 0; i < queue.size(); ++i) {
            const DWORD parent = queue[i];
            const auto created = tree.at(parent).created;
            for (const auto& [pid, entry] : snap.entries) {
                if (entry.parent != parent) continue;
                if (pid == otherRoot) { flag("nestedRoots"); continue; }
                if (tree.count(pid)) { flag("ancestryCycle"); continue; }
                if (measure(pid, entry, created, snap.cutoff, root)) queue.push_back(pid);
            }
        }
        midpoint = start + (Clock::now() - start) / 2;
    }

    // Bracket each read with two process lists. Reject a partial tree even
    // if it had the same process count or helper names in adjacent ticks.
    void check(const Snapshot& after) {
        for (const auto& [pid, member] : tree) {
            auto end = after.entries.find(pid);
            if (end == after.entries.end() || end->second.parent != member.parent ||
                end->second.image != member.image) flag("treeChangedDuringRead");
        }
        for (const auto& [pid, entry] : after.entries)
            if (tree.count(entry.parent) && !tree.count(pid)) flag("unmeasuredChild");
    }
    void compare(const Reading& previous) {
        for (const auto& [pid, member] : tree) {
            const auto it = previous.tree.find(pid);
            if (it == previous.tree.end()) { ++born; continue; }
            const auto& old = it->second;
            if (old.created != member.created) {
                ++born;
                ++gone;
                flag("pidReused");
            } else {
                if (old.parent != member.parent || old.image != member.image) flag("identityChanged");
                if (member.cpu < old.cpu) flag("cpuRegressed");
            }
        }
        for (const auto& [pid, member] : previous.tree)
            if (!tree.count(pid)) ++gone;
        if (born || gone) flag("membershipChanged");
    }
};

void report(std::ostream& out, const Root& root, const Reading& rec, const Reading* old,
            Time first, DWORD cpus) {
    const double duration = old ? milliseconds(old->midpoint, rec.midpoint) : 0;
    out << "{\"name\":" << quote(root.image)
        << ",\"elapsedMs\":" << milliseconds(first, rec.midpoint)
        << ",\"intervalMs\":" << duration
        << ",\"processCount\":" << rec.tree.size()
        << ",\"groups\":{";
    bool comma = false;
    for (const auto& [image, count] : rec.groups) {
        if (comma) out << ',';
        out << quote(image) << ':' << count;
        comma = true;
    }
    out << "},\"privateWorkingSetBytes\":" << rec.privateWS
        << ",\"privateBytes\":" << rec.committed
        << ",\"workingSetBytes\":" << rec.workingSet
        << ",\"kernel100ns\":" << rec.kernel
        << ",\"user100ns\":" << rec.user
        << ",\"cpu100ns\":" << rec.cpu();
    if (old && duration > 0 && rec.flags.empty() && old->flags.empty() && rec.cpu() >= old->cpu()) {
        const Ticks delta = rec.cpu() - old->cpu();
        out << ",\"cpuDelta100ns\":" << delta << ",\"cpuHostPct\":"
            << (static_cast<double>(delta) / 10000.0 / duration / cpus * 100.0);
    } else out << ",\"cpuDelta100ns\":null,\"cpuHostPct\":null";
    out << ",\"born\":" << rec.born << ",\"gone\":" << rec.gone << ",\"flags\":[";
    comma = false;
    for (const auto& reason : rec.flags) {
        if (comma) out << ',';
        out << '"' << reason << '"';
        comma = true;
    }
    out << "]}";
}

DWORD number(const Name& value) {
    Ticks parsed = 0;
    if (value.empty()) throw 1;
    for (const wchar_t c : value) {
        if (c < L'0' || c > L'9') throw 1;
        parsed = parsed * 10 + (c - L'0');
        if (parsed > MAXDWORD) throw 1;
    }
    if (!parsed) throw 1;
    return static_cast<DWORD>(parsed);
}
Root parseRoot(const Name& id, Name image) {
    if (image.empty() || image.find_first_of(L"\\/:") != Name::npos || image.size() >= MAX_PATH)
        throw 1;
    if (image.size() < 4 || _wcsicmp(image.c_str() + image.size() - 4, L".exe")) image += L".exe";
    return {number(id), image};
}
struct Options {
    std::array<Root, 2> roots;
    DWORD interval = 1000, count = 0;
    Name output;
    Options(int argc, wchar_t** argv) {
        if (argc < 9 || argc % 2 != 1) throw 1;
        roots = {parseRoot(argv[1], argv[2]), parseRoot(argv[3], argv[4])};
        if (roots[0].pid == roots[1].pid) throw 1;
        DWORD seconds = 0;
        bool haveInterval = false;
        for (int i = 5; i < argc; i += 2) {
            const Name option = argv[i], value = argv[i+1];
            if (option == L"--out" && output.empty()) output = value;
            else if (option == L"--samples" && !count) count = number(value);
            else if (option == L"--seconds" && !seconds) seconds = number(value);
            else if (option == L"--interval-ms" && !haveInterval) {
                interval = number(value);
                haveInterval = true;
            } else throw 1;
        }
        if (output.empty() || (!count == !seconds) || interval < 100 || interval > 60000) throw 1;
        if (seconds) {
            if (seconds > 86400 || (seconds * 1000) % interval) throw 1;
            count = seconds * 1000 / interval + 1;
        }
        if ((static_cast<Ticks>(count) - 1) * interval > 86400000) throw 1;
    }
};

void emit(HANDLE file, const std::string& text) {
    DWORD written = 0;
    if (!WriteFile(file, text.data(), static_cast<DWORD>(text.size()), &written, nullptr) ||
        written != text.size()) throw 2;
}

int run(Options options) {
    const DWORD cpus = GetActiveProcessorCount(ALL_PROCESSOR_GROUPS);
    if (!cpus) throw 2;
    Handle output(CreateFileW(options.output.c_str(), GENERIC_WRITE, FILE_SHARE_READ, nullptr,
        CREATE_NEW, FILE_ATTRIBUTE_NORMAL, nullptr));
    if (output.h == INVALID_HANDLE_VALUE) throw 2;
    emit(output.h, "{\"schema\":1,\"logicalProcessors\":" + std::to_string(cpus) +
        ",\"requestedSamples\":" + std::to_string(options.count) +
        ",\"intervalMs\":" + std::to_string(options.interval) + ",\"samples\":[\n");

    std::array<Reading, 2> previous{};
    std::array<Time, 2> first{};
    Time firstTick{};
    bool valid = true;
    DWORD written = 0;
    const auto epoch = Clock::now();
    for (DWORD tick = 0; tick < options.count; ++tick) {
        const Time due = epoch + std::chrono::milliseconds(tick * options.interval);
        std::this_thread::sleep_until(due);
        const Time begin = Clock::now();
        std::array<Reading, 2> readings{};
        Snapshot before, after;
        const bool started = before.read();
        if (started) {
            for (size_t i = 0; i < 2; ++i)
                readings[i].read(before, options.roots[i], options.roots[1-i].pid);
        }
        const bool finished = started && after.read();
        const Time end = Clock::now();
        const Time midpoint = begin + (end - begin) / 2;
        if (!tick) firstTick = midpoint;
        const double cost = milliseconds(begin, end);
        const double late = milliseconds(due, begin);

        std::ostringstream json;
        json << std::fixed << std::setprecision(6)
             << (tick ? ",\n" : "") << "{\"tick\":" << tick
             << ",\"elapsedMs\":" << milliseconds(firstTick, midpoint)
             << ",\"sampleCostMs\":" << cost << ",\"lateMs\":" << late << ",\"apps\":[";
        bool stop = !finished;
        for (size_t i = 0; i < 2; ++i) {
            auto& current = readings[i];
            if (!started) current.midpoint = midpoint;
            if (finished) current.check(after);
            else current.flag("snapshotFailed");
            if (cost > options.interval * 0.2 || late > options.interval * 0.2)
                current.flag("timingSlip");
            if (tick) current.compare(previous[i]);
            else first[i] = current.midpoint;
            if (current.rootLost || current.flags.count("nestedRoots")) stop = true;
            if (!current.flags.empty()) valid = false;
            if (i) json << ',';
            report(json, options.roots[i], current, tick ? &previous[i] : nullptr, first[i], cpus);
        }
        emit(output.h, json.str() + "]}");
        ++written;
        if (stop) break;
        previous = std::move(readings);
    }
    const bool complete = written == options.count;
    emit(output.h, std::string("\n],\"complete\":") + (complete ? "true" : "false") +
        ",\"valid\":" + (valid && complete ? "true" : "false") + "}\n");
    if (!FlushFileBuffers(output.h)) throw 2;
    return valid && complete ? 0 : 2;
}

int wmain(int argc, wchar_t** argv) {
    try { return run(Options(argc, argv)); }
    catch (int kind) {
        if (kind == 1) std::cerr << "Usage: counter PID1 IMAGE1 PID2 IMAGE2 "
            "(--seconds N | --samples N) [--interval-ms 1000] --out NEW.json\n";
        else std::cerr << "Cannot create a new output, write samples, or read processor count.\n";
        return 1;
    }
}
