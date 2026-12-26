#pragma once

// This header is used by both the native picker and the desktop host.
// The project defines WIN32_LEAN_AND_MEAN before including windows.h.
#include <windows.h>
#include <winsock2.h>
#include <ws2tcpip.h>
#include <bcrypt.h>
#include <algorithm>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#pragma comment(lib, "bcrypt.lib")
#pragma comment(lib, "normaliz.lib")
#pragma comment(lib, "ws2_32.lib")

namespace harmony {

struct Server {
    std::wstring name, origin;
    bool pinned = false;
};

struct ServerList {
    std::vector<Server> entries;
    std::wstring selected;
};

namespace store {

inline constexpr size_t maxServers = 64;
inline constexpr size_t maxBytes = 32 * 1024;
inline constexpr wchar_t hex[] = L"0123456789abcdef";

inline bool space(wchar_t ch) {
    return ch == L' ' || ch == 0xa0 || ch == 0x1680 || (ch >= 0x2000 && ch <= 0x200a) ||
           ch == 0x202f || ch == 0x205f || ch == 0x3000;
}

inline std::wstring_view trim(std::wstring_view text) {
    while (!text.empty() && space(text.front())) text.remove_prefix(1);
    while (!text.empty() && space(text.back())) text.remove_suffix(1);
    return text;
}

inline wchar_t lower(wchar_t ch) {
    return ch >= L'A' && ch <= L'Z' ? static_cast<wchar_t>(ch + (L'a' - L'A')) : ch;
}

inline bool digit(wchar_t ch) { return ch >= L'0' && ch <= L'9'; }
inline bool hexDigit(wchar_t ch) { return digit(ch) || (lower(ch) >= L'a' && lower(ch) <= L'f'); }

// Numeric final labels can invoke a browser's non-decimal IPv4 parser.
// Accept exactly four canonical octets, never short, hex or octal forms.
inline bool ipv4(std::wstring_view host) {
    for (int part = 0; part < 4; ++part) {
        const size_t dot = host.find(L'.');
        const auto octet = host.substr(0, dot);
        if ((dot == host.npos) != (part == 3) || octet.empty() || octet.size() > 3 ||
            (octet.size() > 1 && octet.front() == L'0')) return false;
        int value = 0;
        for (wchar_t ch : octet) {
            if (!digit(ch)) return false;
            value = value * 10 + ch - L'0';
        }
        if (value > 255) return false;
        if (dot != host.npos) host.remove_prefix(dot + 1);
    }
    return true;
}

inline bool validLabel(std::wstring_view label) {
    if (label.empty() || label.size() > 63 || label.front() == L'-' || label.back() == L'-') return false;
    for (wchar_t ch : label)
        if (!(digit(ch) || (ch >= L'a' && ch <= L'z') || ch == L'-')) return false;
    if (label.substr(0, 4) != L"xn--") return true;
    // Accept only actual ASCII IDNA labels. Keep their network spelling
    // visible, including the xn-- prefix, in all trust and storage decisions.
    wchar_t unicode[128], ascii[64];
    const int count = IdnToUnicode(IDN_USE_STD3_ASCII_RULES, label.data(),
                                   static_cast<int>(label.size()), unicode, 128);
    if (count <= 0 || std::all_of(unicode, unicode + count, [](wchar_t ch) { return ch < 128; }))
        return false;
    const int length = IdnToAscii(IDN_USE_STD3_ASCII_RULES, unicode, count, ascii, 64);
    return length > 0 && std::wstring_view(ascii, static_cast<size_t>(length)) == label;
}

inline bool validHost(std::wstring_view host) {
    if (host.empty() || host.size() > 253 || host.back() == L'.') return false;
    const size_t last = host.rfind(L'.');
    const auto tail = last == host.npos ? host : host.substr(last + 1);
    if (std::all_of(tail.begin(), tail.end(), digit)) return ipv4(host);
    if (tail.substr(0, 2) == L"0x" && std::all_of(tail.begin() + 2, tail.end(), hexDigit)) return false;
    for (;;) {
        const size_t dot = host.find(L'.');
        if (!validLabel(host.substr(0, dot))) return false;
        if (dot == host.npos) return true;
        host.remove_prefix(dot + 1);
    }
}

inline bool canonicalHost(std::wstring_view authority, std::wstring& output) {
    if (authority.empty()) return false;
    if (authority.front() == L'[') {
        const auto end = authority.find(L']');
        if (end == authority.npos || end <= 1 || end > 40) return false;
        const std::wstring literal(authority.substr(1, end - 1));
        for (wchar_t ch : literal) if (ch != L':' && !hexDigit(ch)) return false;
        IN6_ADDR addr{};
        wchar_t normalized[INET6_ADDRSTRLEN]{};
        if (InetPtonW(AF_INET6, literal.c_str(), &addr) != 1 ||
            !InetNtopW(AF_INET6, &addr, normalized, INET6_ADDRSTRLEN)) return false;
        output = L"[" + std::wstring(normalized) + L"]";
        if (output.find(L'.') != output.npos) return false;
        authority.remove_prefix(end + 1);
    } else {
        const auto host = authority.substr(0, authority.find(L':'));
        if (!validHost(host)) return false;
        output.assign(host);
        authority.remove_prefix(host.size());
    }
    if (authority.empty()) return true;
    if (authority.front() != L':' || authority.size() < 2 || authority.size() > 6) return false;
    int port = 0;
    for (wchar_t ch : authority.substr(1)) {
        if (!digit(ch)) return false;
        port = port * 10 + ch - L'0';
    }
    if (port == 0 || port > 65535) return false;
    if (port != 443) output += L":" + std::to_wstring(port);
    return true;
}

inline std::wstring hexString(const BYTE* bytes, size_t count) {
    std::wstring text;
    text.reserve(count * 2);
    for (size_t i = 0; i < count; ++i) {
        text += hex[bytes[i] >> 4];
        text += hex[bytes[i] & 15];
    }
    return text;
}

} // namespace store

// A fragment is for one navigation only. It never enters Server or ServerList.
inline bool parseServer(std::wstring_view input, std::wstring& origin, std::wstring& fragment,
                        std::wstring& error) {
    std::wstring address;
    if (input.size() <= 512) address.assign(store::trim(input));
    origin.clear();
    fragment.clear();
    error = L"Enter a host or an HTTPS address without credentials, a path or a query.";
    if (address.empty()) return false;
    for (wchar_t ch : address) if (ch <= 32 || ch > 126) return false;
    std::wstring destination;
    const auto hash = address.find(L'#');
    if (hash != address.npos) {
        destination = address.substr(hash);
        address.resize(hash);
        if (destination != L"#join") {
            if (destination.size() != 72 || destination.compare(0, 8, L"#invite=") != 0 ||
                !std::all_of(destination.begin() + 8, destination.end(), store::hexDigit)) {
                error = L"Use the server address, its join link or a complete invitation link.";
                return false;
            }
            std::transform(destination.begin() + 8, destination.end(), destination.begin() + 8, store::lower);
        }
    }
    if (!address.empty() && address.back() == L'/') address.pop_back();
    if (address == L"http://127.0.0.1:9394") {
        origin = address;
    } else {
        std::transform(address.begin(), address.end(), address.begin(), store::lower);
        std::wstring_view authority(address);
        if (authority.substr(0, 8) == L"https://") authority.remove_prefix(8);
        if (authority.substr(0, 7) == L"http://") {
            error = L"Use HTTPS. Only http://127.0.0.1:9394 supports local HTTP.";
            return false;
        }
        std::wstring normalized;
        if (!store::canonicalHost(authority, normalized)) return false;
        origin = L"https://" + normalized;
    }
    fragment = std::move(destination);
    error.clear();
    return true;
}

inline bool serverName(std::wstring_view input, std::wstring& name, std::wstring& error) {
    const auto label = store::trim(input);
    std::wstring candidate;
    if (label.size() <= 48) candidate.assign(label);
    name.clear();
    error = L"Enter a server name of 1 to 48 characters.";
    if (candidate.empty()) return false;
    error = L"Choose a name without control characters, hidden directions or invitation links.";
    if (!WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, candidate.data(),
            static_cast<int>(candidate.size()), nullptr, 0, nullptr, nullptr)) return false;
    bool visible = false;
    for (wchar_t ch : candidate) {
        if (ch < 32 || (ch >= 0x7f && ch <= 0x9f) || ch == 0xad || ch == 0x61c || ch == 0x180e ||
            ch == 0x200b || ch == 0x200e || ch == 0x200f || (ch >= 0x2028 && ch <= 0x202e) ||
            (ch >= 0x2060 && ch <= 0x206f) || ch == 0xfeff || (ch >= 0xfff9 && ch <= 0xfffb) ||
            ch == 0xfffe || ch == 0xffff) return false;
        // Joiners and variation selectors are legitimate in names and emoji,
        // but a label made entirely of them is blank in the native picker.
        if (!store::space(ch) && ch != 0x200c && ch != 0x200d && ch != 0x034f &&
            !(ch >= 0xfe00 && ch <= 0xfe0f)) visible = true;
    }
    if (!visible) return false;
    std::wstring folded = candidate;
    std::transform(folded.begin(), folded.end(), folded.begin(), store::lower);
    if (folded.find(L"invite=") != folded.npos) return false;
    name = std::move(candidate);
    error.clear();
    return true;
}

// Match the first 16 bytes of the SHA-256 digest used by windows/build.ps1.
inline std::wstring serverId(std::wstring_view origin) {
    std::wstring canonical, fragment, error;
    if (!parseServer(origin, canonical, fragment, error) || canonical != origin) return {};
    std::vector<BYTE> ascii;
    ascii.reserve(origin.size());
    for (wchar_t ch : origin) ascii.push_back(static_cast<BYTE>(ch));
    BYTE digest[32]{};
    if (BCryptHash(BCRYPT_SHA256_ALG_HANDLE, nullptr, 0, ascii.data(),
                   static_cast<ULONG>(ascii.size()), digest, sizeof(digest)) < 0) return {};
    return store::hexString(digest, 16);
}

namespace store {

// The complete file is UTF-8 with LF terminators:
//   signature, selected origin, then one origin<TAB>name per custom server.
// Revalidate on both paths so pasted credentials cannot reach the file.
inline constexpr std::wstring_view signature = L"Harmony servers 1\n";

inline bool validOrigin(std::wstring_view value) {
    std::wstring origin, fragment, error;
    return parseServer(value, origin, fragment, error) && fragment.empty() && value == origin;
}

inline bool validEntry(const Server& entry) {
    if (!validOrigin(entry.origin)) return false;
    // Built-in labels come from the application and never enter the file.
    if (entry.pinned) return true;
    std::wstring name, error;
    return serverName(entry.name, name, error) && name == entry.name;
}

inline bool contains(const ServerList& list, std::wstring_view origin) {
    return std::any_of(list.entries.begin(), list.entries.end(),
        [origin](const Server& server) { return server.origin == origin; });
}

inline bool selectedExists(const ServerList& list) {
    return list.entries.empty() ? list.selected.empty() : contains(list, list.selected);
}

inline bool encode(const ServerList& list, std::string& bytes) {
    if (list.entries.size() > maxServers || !selectedExists(list)) return false;
    std::wstring text(signature);
    text += list.selected + L'\n';
    for (size_t i = 0; i < list.entries.size(); ++i) {
        const auto& entry = list.entries[i];
        if (!validEntry(entry)) return false;
        for (size_t j = 0; j < i; ++j)
            if (list.entries[j].origin == entry.origin) return false;
        if (!entry.pinned) text += entry.origin + L'\t' + entry.name + L'\n';
    }
    bytes.resize(maxBytes);
    const int length = WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, text.data(),
        static_cast<int>(text.size()), bytes.data(), static_cast<int>(maxBytes), nullptr, nullptr);
    if (!length) return false;
    bytes.resize(static_cast<size_t>(length));
    return true;
}

inline bool decode(std::string_view bytes, ServerList& list) {
    std::wstring text(bytes.size(), 0);
    const int count = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, bytes.data(),
        static_cast<int>(bytes.size()), text.data(), static_cast<int>(text.size()));
    if (!count) return false;
    text.resize(static_cast<size_t>(count));
    std::wstring_view rest(text);
    if (rest.substr(0, signature.size()) != signature) return false;
    rest.remove_prefix(signature.size());
    const auto end = rest.find(L'\n');
    if (end == rest.npos) return false;
    // Build a separate candidate. A truncated or malformed final row must
    // leave the caller's pinned servers, current selection and order intact.
    ServerList candidate;
    candidate.selected.assign(rest.substr(0, end));
    rest.remove_prefix(end + 1);
    for (const auto& fixed : list.entries) {
        if (!fixed.pinned) continue;
        if (candidate.entries.size() == maxServers || !validEntry(fixed) || contains(candidate, fixed.origin))
            return false;
        candidate.entries.push_back(fixed);
    }
    std::vector<std::wstring_view> seen;
    while (!rest.empty()) {
        const auto newline = rest.find(L'\n');
        if (newline == rest.npos || seen.size() == maxServers) return false;
        const auto line = rest.substr(0, newline);
        rest.remove_prefix(newline + 1);
        const auto tab = line.find(L'\t');
        if (tab == line.npos) return false;
        const auto origin = line.substr(0, tab);
        if (std::find(seen.begin(), seen.end(), origin) != seen.end()) return false;
        seen.push_back(origin);
        Server entry{std::wstring(line.substr(tab + 1)), std::wstring(origin)};
        if (!validEntry(entry)) return false;
        // An update may have made a previously custom origin a built-in.
        // Its trusted label and pinned status always win.
        if (contains(candidate, origin)) continue;
        if (candidate.entries.size() == maxServers) return false;
        candidate.entries.push_back(std::move(entry));
    }
    if (!selectedExists(candidate)) return false;
    list = std::move(candidate);
    return true;
}

inline bool localFile(const std::wstring& file) {
    if (file.empty() || file.find(L'\0') != file.npos) return false;
    // The application supplies a local filename, never a UNC path, pipe,
    // device namespace or alternate stream from the server picker.
    if (file.size() >= 2 && (file[0] == L'\\' || file[0] == L'/') &&
        (file[1] == L'\\' || file[1] == L'/')) return false;
    return file.find(L':', file.size() > 1 && file[1] == L':' ? 2 : 0) == file.npos;
}

struct File {
    HANDLE handle;
    explicit File(HANDLE value) : handle(value) {}
    File(const File&) = delete;
    File& operator=(const File&) = delete;
    bool close() {
        return handle == INVALID_HANDLE_VALUE || CloseHandle(std::exchange(handle, INVALID_HANDLE_VALUE));
    }
    ~File() { close(); }
};

} // namespace store

inline bool loadServers(const std::wstring& file, ServerList& list) {
    if (!store::localFile(file)) return false;
    store::File source(CreateFileW(file.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_DELETE,
        nullptr, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT, nullptr));
    if (source.handle == INVALID_HANDLE_VALUE) return GetLastError() == ERROR_FILE_NOT_FOUND;
    BY_HANDLE_FILE_INFORMATION info{};
    if (GetFileType(source.handle) != FILE_TYPE_DISK || !GetFileInformationByHandle(source.handle, &info) ||
        (info.dwFileAttributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) ||
        info.nFileSizeHigh || !info.nFileSizeLow || info.nFileSizeLow > store::maxBytes) return false;
    std::string bytes(info.nFileSizeLow, 0);
    DWORD length = 0;
    if (!ReadFile(source.handle, bytes.data(), info.nFileSizeLow, &length, nullptr) ||
        length != info.nFileSizeLow) return false;
    return store::decode(bytes, list);
}

inline bool saveServers(const std::wstring& file, const ServerList& list) {
    std::string bytes;
    if (!store::localFile(file) || !store::encode(list, bytes)) return false;
    const DWORD attributes = GetFileAttributesW(file.c_str());
    if (attributes == INVALID_FILE_ATTRIBUTES) {
        if (GetLastError() != ERROR_FILE_NOT_FOUND) return false;
    } else if (attributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) {
        return false;
    }
    // A same-directory rename replaces the old complete file only after all
    // new bytes have reached disk. Never truncate a working list in place.
    BYTE nonce[12]{};
    if (BCryptGenRandom(nullptr, nonce, sizeof(nonce), BCRYPT_USE_SYSTEM_PREFERRED_RNG) < 0) return false;
    const std::wstring temp = file + L".tmp-" + store::hexString(nonce, sizeof(nonce));
    store::File target(CreateFileW(temp.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_NEW,
        FILE_ATTRIBUTE_NORMAL, nullptr));
    if (target.handle == INVALID_HANDLE_VALUE) return false;
    DWORD written = 0;
    const bool complete = WriteFile(target.handle, bytes.data(), static_cast<DWORD>(bytes.size()),
        &written, nullptr) && written == bytes.size() && FlushFileBuffers(target.handle);
    if (target.close() && complete &&
        MoveFileExW(temp.c_str(), file.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH))
        return true;
    DeleteFileW(temp.c_str());
    return false;
}

} // namespace harmony
