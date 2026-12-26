// Harmony for Windows. Native window and message pump, Evergreen WebView2 engine.
// All UI and WebView callbacks run on the same STA. There is no JS-to-native bridge.
#include <windows.h>
#include <windowsx.h>
#include <dwmapi.h>
#include <shlobj.h>
#include <shellapi.h>
#include <winhttp.h>
#include <wrl.h>
#include <WebView2.h>
#include <algorithm>
#include <string>
#include <string_view>
#include <vector>
#include <optional>
#include "Edition.h"
#include "ServerBar.h"
#include "ServerDialog.h"
#include "Version.h"

using Microsoft::WRL::Callback;
using Microsoft::WRL::ComPtr;

namespace {
constexpr auto& appClass=edition::appClass;
constexpr wchar_t title[]=L"Harmony";
constexpr wchar_t releaseMarker[]=L"Harmony.Desktop.Release." TEXT(HARMONY_RELEASE);
constexpr UINT appError = WM_APP+1;
constexpr UINT closeResult = WM_APP+2;
constexpr UINT openLink = WM_APP+3;
constexpr UINT serverAction = WM_APP+4;
constexpr COLORREF background = RGB(21,21,27);

HWND window = nullptr;
HBRUSH brush = nullptr;
ComPtr<ICoreWebView2Controller> controller;
ComPtr<ICoreWebView2> view;
std::vector<ComPtr<ICoreWebView2DownloadOperation>> downloads;
WINDOWPLACEMENT previous = {sizeof(WINDOWPLACEMENT)};
LONG_PTR previousStyle = 0;
bool loaded = false, confirming = false, failed = false, editing = false;
UINT_PTR closeSequence = 0, pendingClose = 0, generation = 0;
desktop::ServerBar serverBar;
harmony::ServerList servers;
std::wstring origin, profileBase, configFile, pendingLink, navigationFragment;
bool configOK=false, startWithCallMotion=false;

struct Destination {
    harmony::ServerList servers;
    std::wstring fragment;
};
std::optional<Destination> destination;

void beginView();
void fit();
void fullScreen(bool enter);

struct TaskString {
    LPWSTR value = nullptr;
    ~TaskString() { CoTaskMemFree(value); }
};

struct HttpHandle {
    HINTERNET value;
    ~HttpHandle() { if (value) WinHttpCloseHandle(value); }
};

// The optional --check probe uses the same origin and port as the web app.
int checkServer() {
    URL_COMPONENTS parts{};
    parts.dwStructSize = sizeof(parts);
    parts.dwHostNameLength = DWORD(-1);
    if (!WinHttpCrackUrl(edition::home,0,0,&parts) || !parts.dwHostNameLength) return 1;
    const std::wstring host(parts.lpszHostName,parts.dwHostNameLength);
    const bool secure = parts.nScheme==INTERNET_SCHEME_HTTPS;
    HttpHandle session{WinHttpOpen(L"Harmony/" TEXT(HARMONY_RELEASE),
        secure ? WINHTTP_ACCESS_TYPE_AUTOMATIC_PROXY : WINHTTP_ACCESS_TYPE_NO_PROXY,
        WINHTTP_NO_PROXY_NAME,WINHTTP_NO_PROXY_BYPASS,0)};
    if (!session.value || !WinHttpSetTimeouts(session.value,9000,9000,9000,9000)) return 1;
    HttpHandle server{WinHttpConnect(session.value,host.c_str(),parts.nPort,0)};
    if (!server.value) return 1;
    HttpHandle request{WinHttpOpenRequest(server.value,L"GET",L"/api/setup",nullptr,
        WINHTTP_NO_REFERER,WINHTTP_DEFAULT_ACCEPT_TYPES,secure ? WINHTTP_FLAG_SECURE : 0)};
    DWORD noRedirect = WINHTTP_OPTION_REDIRECT_POLICY_NEVER;
    if (!request.value || !WinHttpSetOption(request.value,WINHTTP_OPTION_REDIRECT_POLICY,
        &noRedirect,sizeof(noRedirect)) ||
        !WinHttpSendRequest(request.value,nullptr,0,nullptr,0,0,0) ||
        !WinHttpReceiveResponse(request.value,nullptr)) return 1;
    DWORD status = 0, length = sizeof(status);
    if (!WinHttpQueryHeaders(request.value,WINHTTP_QUERY_STATUS_CODE|WINHTTP_QUERY_FLAG_NUMBER,
                             nullptr,&status,&length,nullptr) || status != 200) return 1;
    std::string json;
    for (;;) {
        char buffer[1024];
        DWORD read = 0;
        if (!WinHttpReadData(request.value,buffer,sizeof(buffer),&read)) return 1;
        if (!read) break;
        if (json.size()+read > 16384) return 1;
        json.append(buffer,read);
    }
    json.erase(std::remove_if(json.begin(),json.end(),
        [](char ch){ return ch==' ' || ch=='\t' || ch=='\r' || ch=='\n'; }),json.end());
    return json.find("\"needed\":false") != std::string::npos ? 0 : 2;
}

bool trusted(LPCWSTR uri) {
    // The trailing slash is part of the comparison. Paths include service-worker downloads.
    return uri && std::wstring_view(uri).find(origin)==0;
}

// The executable embeds the UI for the configured origin. No native bridge.
std::wstring textResource(int id) {
    const auto resource=FindResourceW(nullptr,MAKEINTRESOURCEW(id),RT_RCDATA);
    if (!resource) return {};
    const auto bytes=static_cast<int>(SizeofResource(nullptr,resource));
    const auto data=static_cast<const char*>(LockResource(LoadResource(nullptr,resource)));
    if (!data || bytes<=0) return {};
    const int n=MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,data,bytes,nullptr,0);
    if (!n) return {};
    std::wstring result(n,L'\0');
    if (!MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,data,bytes,result.data(),n)) return {};
    return result;
}

bool ensureFolder(const std::wstring& path) {
    const auto result=SHCreateDirectoryExW(nullptr,path.c_str(),nullptr);
    if (result!=ERROR_SUCCESS && result!=ERROR_ALREADY_EXISTS) return false;
    const DWORD flags=GetFileAttributesW(path.c_str());
    return flags!=INVALID_FILE_ATTRIBUTES && (flags&FILE_ATTRIBUTE_DIRECTORY) &&
        !(flags&FILE_ATTRIBUTE_REPARSE_POINT);
}

bool initServers() {
    TaskString data;
    if (FAILED(SHGetKnownFolderPath(FOLDERID_LocalAppData,KF_FLAG_CREATE,nullptr,&data.value))) return false;
    profileBase=std::wstring(data.value)+edition::profile;
    if (!ensureFolder(profileBase)) return false;
    configFile=profileBase+L"\\servers.v1";
    servers.selected=edition::home;
    servers.entries.push_back({*edition::label ? std::wstring(edition::label) :
        desktop::labelFor(edition::home),edition::home,true});
    if (*edition::second && servers.selected!=edition::second)
        servers.entries.push_back({desktop::labelFor(edition::second),edition::second,true});
    configOK=harmony::loadServers(configFile,servers);
    const auto marker=GetFileAttributesW((profileBase+L"\\call-animations.on").c_str());
    startWithCallMotion=marker!=INVALID_FILE_ATTRIBUTES && !(marker&(FILE_ATTRIBUTE_DIRECTORY|FILE_ATTRIBUTE_REPARSE_POINT));
    return true;
}

// Never provide a web page with the saved-server list or another host's
// configuration. Only the primary server can receive its custom update script.
std::wstring desktopScript() {
    const bool home=servers.selected==edition::home;
    auto script=textResource(home?103:edition::secondaryScript);
    auto fill=[&](std::wstring_view name,const std::wstring& value) {
        const auto pos=script.find(name);
        if (pos==std::wstring::npos) return false;
        script.replace(pos,name.size(),value);
        return true;
    };
    if (!fill(L"__HARMONY_ORIGIN__",origin) ||
        !fill(L"__HARMONY_VERSION__",TEXT(HARMONY_RELEASE))) return {};
    if (script.find(L"__HARMONY_DEFAULT_MOTION__")!=std::wstring::npos)
        fill(L"__HARMONY_DEFAULT_MOTION__",startWithCallMotion?L"on":L"system");
    if (script.find(L"__HARMONY_PUBLIC_KEY__")!=std::wstring::npos) {
        if (!home) return {};
        const auto key=textResource(104);
        if (key.empty() || key.find_first_not_of(L"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=")!=std::wstring::npos ||
            !fill(L"__HARMONY_PUBLIC_KEY__",key)) return {};
    }
    return script;
}

bool httpLink(LPCWSTR uri) {
    if (!uri || wcslen(uri)>8192 || wcspbrk(uri,L"\"\\\r\n\t ")!=nullptr) return false;
    const std::wstring_view s(uri);
    if (s.find(L"https://")!=0 && s.find(L"http://")!=0) return false;
    URL_COMPONENTS parts{};
    parts.dwStructSize = sizeof(parts);
    parts.dwHostNameLength = parts.dwUserNameLength = parts.dwPasswordLength = DWORD(-1);
    return WinHttpCrackUrl(uri,0,0,&parts) && parts.dwHostNameLength>0 &&
        !parts.dwUserNameLength && !parts.dwPasswordLength;
}

void reportFailure(HRESULT hr) {
    if (window && !failed) {
        failed = true;
        PostMessageW(window,appError,static_cast<WPARAM>(hr),static_cast<LPARAM>(generation));
    }
}

void fit() {
    if (!window) return;
    const int offset=serverBar.layout(previousStyle!=0);
    if (!controller) return;
    if (IsIconic(window)) {
        // Stop painting, but never suspend active WebRTC calls or in-flight uploads.
        controller->put_IsVisible(FALSE);
        return;
    }
    RECT client{};
    GetClientRect(window,&client);
    client.top=offset;
    controller->put_Bounds(client);
    controller->put_IsVisible(TRUE);
}

void fullScreen(bool enter) {
    if (!window || enter==(previousStyle!=0)) return;
    if (enter) {
        MONITORINFO mi{sizeof(MONITORINFO)};
        if (!GetWindowPlacement(window,&previous) ||
            !GetMonitorInfoW(MonitorFromWindow(window,MONITOR_DEFAULTTONEAREST),&mi)) return;
        previousStyle = GetWindowLongPtrW(window,GWL_STYLE);
        SetWindowLongPtrW(window,GWL_STYLE,previousStyle & ~static_cast<LONG_PTR>(WS_OVERLAPPEDWINDOW));
        const auto& r=mi.rcMonitor;
        SetWindowPos(window,HWND_TOP,r.left,r.top,r.right-r.left,r.bottom-r.top,
                     SWP_FRAMECHANGED|SWP_NOOWNERZORDER);
    } else {
        SetWindowLongPtrW(window,GWL_STYLE,previousStyle);
        previousStyle = 0;
        SetWindowPlacement(window,&previous);
        SetWindowPos(window,nullptr,0,0,0,0,
                     SWP_FRAMECHANGED|SWP_NOMOVE|SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE);
    }
    fit();
}

bool activeDownloads() {
    downloads.erase(std::remove_if(downloads.begin(),downloads.end(),[](const auto& download) {
        COREWEBVIEW2_DOWNLOAD_STATE state{};
        return FAILED(download->get_State(&state)) || state!=COREWEBVIEW2_DOWNLOAD_STATE_IN_PROGRESS;
    }),downloads.end());
    return !downloads.empty();
}

void wipe(std::wstring& s) {
    if (!s.empty()) SecureZeroMemory(s.data(),s.size()*sizeof(wchar_t));
    s.clear();
}

void discardDestination() {
    if (destination) wipe(destination->fragment);
    destination.reset();
}

void detach() {
    ++generation;
    wipe(navigationFragment); pendingLink.clear(); downloads.clear();
    loaded=false;
    if (controller) {
        controller->put_IsVisible(FALSE);
        controller->Close();
    }
    view.Reset();
    controller.Reset();
    fullScreen(false);
}

bool saveList(const harmony::ServerList& next) {
    if (configOK && harmony::saveServers(configFile,next)) return true;
    MessageBoxW(window,configOK
        ? L"Harmony couldn't save the server list. Check the free space and permissions on this PC. Your current server is still open."
        : L"Harmony couldn't read your saved list. It has been left untouched. Close the app and restore servers.v1 from a backup or move it aside.",
        title,MB_ICONWARNING|MB_OK);
    return false;
}

void acceptDestination() {
    if (!destination) return;
    auto next=std::move(*destination);
    destination.reset();
    // Reconnecting alone never needs to write the list. Keep built-in
    // servers usable if a damaged list could not be read at startup.
    if ((next.servers.entries.size()!=servers.entries.size() ||
         (next.servers.selected!=servers.selected && configOK)) && !saveList(next.servers)) {
        wipe(next.fragment);
        return;
    }
    detach();
    servers=std::move(next.servers);
    navigationFragment=std::move(next.fragment);
    beginView();
}

// Closing the native controller bypasses beforeunload. Ask the renderer for
// a status only. Never copy message text, form data or an account identifier.
void requestClose() {
    if (pendingClose || confirming) return;
    const auto id=pendingClose=++closeSequence;
    if (activeDownloads()) {PostMessageW(window,closeResult,id,1);return;}
    if (!view || !loaded || failed) {PostMessageW(window,closeResult,id,0);return;}
    if (!SetTimer(window,id,2500,nullptr)) {PostMessageW(window,closeResult,id,3);return;}
    const HRESULT hr=view->ExecuteScript(
        LR"JS((() => {
            if (document.querySelector('#stage:not([hidden])') ||
                !window.dispatchEvent(new Event('beforeunload',{cancelable:true}))) return 1;
            if (!window.dispatchEvent(new Event('harmony-check-drafts',{cancelable:true})) ||
                document.querySelector('#draft')?.value || document.querySelector('#lobby-draft')?.value ||
                document.querySelector('dialog[open]') ||
                Array.from(document.querySelectorAll('#gate:not([hidden]) #signin input'))
                    .some(input => input.value && input.value !== input.defaultValue)) return 2;
            return 0;
        })())JS",
        Callback<ICoreWebView2ExecuteScriptCompletedHandler>(
        [id](HRESULT result,LPCWSTR answer)->HRESULT {
            if (window && pendingClose==id) {
                int status=3;
                if (SUCCEEDED(result) && answer && answer[0]>=L'0' && answer[0]<=L'2' && !answer[1])
                    status=answer[0]-L'0';
                PostMessageW(window,closeResult,id,status);
            }
            return S_OK;
        }).Get());
    if (FAILED(hr)) PostMessageW(window,closeResult,id,3);
}

void finishClose(HWND hwnd,WPARAM id,LPARAM status) {
    if (!pendingClose || pendingClose!=id) return;
    KillTimer(hwnd,id);
    pendingClose=0;
    confirming=true;
    if (activeDownloads()) status=1;
    bool ok=status==0;
    if (!ok) {
        std::wstring note=status==1 ? L"A call or transfer is active. Continuing will stop it." :
            status==2 ? L"A draft, form or invitation may still be open, or a message may be sending. Continuing could discard unsaved work." :
            L"Harmony couldn't check the current window. A call, transfer or unsent draft may be lost.";
        note+=destination?L"\n\nLeave this page and open the selected server?":L"\n\nClose Harmony?";
        ok=MessageBoxW(hwnd,note.c_str(),title,MB_ICONWARNING|MB_YESNO|MB_DEFBUTTON2)==IDYES;
    }
    if (ok && !destination) {DestroyWindow(hwnd);return;}
    if (ok) acceptDestination(); else discardDestination();
    confirming=false;
}

void selectServer(const harmony::ServerList& next,std::wstring fragment={}) {
    if (pendingClose || confirming || destination || desktop::indexOf(next,next.selected)>=next.entries.size()) return;
    destination=Destination{next,std::move(fragment)};
    requestClose();
}

void switchServer(size_t index,std::wstring fragment={}) {
    if (index>=servers.entries.size()) return;
    const auto& selected=servers.entries[index].origin;
    if (servers.selected==selected && fragment.empty() && loaded && !failed) {
        if (controller) controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
        return;
    }
    auto next=servers;
    next.selected=selected;
    selectServer(next,std::move(fragment));
}

void editEntry(bool rename) {
    const auto index=desktop::indexOf(servers,servers.selected);
    if (rename && servers.entries[index].pinned) return;
    harmony::Server item=rename?servers.entries[index]:harmony::Server{};
    std::wstring fragment;
    if (!harmony::editServer(window,servers.entries,item,fragment,rename)) return;
    auto next=servers;
    if (rename) {
        next.entries[index].name=item.name;
        if (saveList(next)) {servers=std::move(next);fit();}
        return;
    }
    const auto existing=desktop::indexOf(servers,item.origin);
    if (existing<servers.entries.size()) {switchServer(existing,std::move(fragment));return;}
    if (servers.entries.size()>=64) {
        MessageBoxW(window,L"Your list has 64 servers. Remove a saved server before adding another.",title,MB_OK|MB_ICONINFORMATION);
        return;
    }
    next.selected=item.origin;
    next.entries.push_back(std::move(item));
    selectServer(next,std::move(fragment));
}

void removeEntry() {
    const auto index=desktop::indexOf(servers,servers.selected);
    if (servers.entries[index].pinned) return;
    const auto warning=L"Remove "+servers.selected+L" from the server list on this PC?\n\n"
        L"This takes you back to the first server. Your account and local profile stay intact. "
        L"Sign out first if you wish to end the session on this computer.";
    if (MessageBoxW(window,warning.c_str(),title,MB_YESNO|MB_DEFBUTTON2|MB_ICONQUESTION)!=IDYES) return;
    auto next=servers;
    next.entries.erase(next.entries.begin()+static_cast<ptrdiff_t>(index));
    next.selected=next.entries.front().origin;
    selectServer(next);
}

void handleServerAction(UINT id) {
    using namespace desktop;
    if (!window || editing || confirming || pendingClose || destination || servers.entries.empty()) return;
    editing=true;
    if (id==serversButton) id=serverBar.menu();
    if (id==addButton) editEntry(false);
    else if (id==renameCmd) editEntry(true);
    else if (id==removeCmd) removeEntry();
    else if (id==reconnectCmd) selectServer(servers);
    else if (id==addressCmd) {
        auto details=std::wstring(L"Current server\n\n")+servers.selected+
            L"\n\nCheck this address before signing in. Each server has a separate account and local profile.";
        MessageBoxW(window,details.c_str(),title,MB_ICONINFORMATION|MB_OK);
    }
    else if (id==releaseCmd)
        ShellExecuteW(window,L"open",L"https://github.com/yandleyick/harmony/releases",nullptr,nullptr,SW_SHOWNORMAL);
    else if (id>=tab0 && id<=tab2) switchServer(serverBar.tab(id));
    else if (id>=chooseBase && id<chooseBase+servers.entries.size()) switchServer(id-chooseBase);
    editing=false;
}

UINT shortcut(UINT key) {
    if (!(GetKeyState(VK_CONTROL)&0x8000) || (GetKeyState(VK_MENU)&0x8000)) return 0;
    if (GetKeyState(VK_SHIFT)&0x8000)
        return key=='S'?desktop::serversButton:key=='A'?desktop::addButton:0;
    if (key>='1' && key<='9' && key-'1'<servers.entries.size()) return desktop::chooseBase+(key-'1');
    return 0;
}

#define CHECK(call) do { const HRESULT result_=(call); if (FAILED(result_)) return result_; } while (false)

HRESULT configure() {
    ComPtr<ICoreWebView2Settings> settings;
    CHECK(view->get_Settings(&settings));
    CHECK(settings->put_AreHostObjectsAllowed(FALSE));
    CHECK(settings->put_IsWebMessageEnabled(FALSE));
    ComPtr<ICoreWebView2Settings4> privacy;
    if (SUCCEEDED(settings.As(&privacy))) {
        privacy->put_IsPasswordAutosaveEnabled(FALSE);
        privacy->put_IsGeneralAutofillEnabled(FALSE);
    }
    ComPtr<ICoreWebView2Controller2> appearance;
    if (SUCCEEDED(controller.As(&appearance)))
        appearance->put_DefaultBackgroundColor(COREWEBVIEW2_COLOR{255,21,21,27});

    // Event handlers do not capture COM objects. Closing the controller detaches them.
    EventRegistrationToken token{};
    const auto serial=generation;
    CHECK(controller->add_AcceleratorKeyPressed(Callback<ICoreWebView2AcceleratorKeyPressedEventHandler>(
        [serial](ICoreWebView2Controller*, ICoreWebView2AcceleratorKeyPressedEventArgs* args)->HRESULT {
            if (serial!=generation || !window) return S_OK;
            COREWEBVIEW2_KEY_EVENT_KIND kind{};
            UINT key{};
            if (FAILED(args->get_KeyEventKind(&kind)) || kind!=COREWEBVIEW2_KEY_EVENT_KIND_KEY_DOWN ||
                FAILED(args->get_VirtualKey(&key))) return S_OK;
            const auto action=shortcut(key);
            if (!action) return S_OK;
            args->put_Handled(TRUE);
            COREWEBVIEW2_PHYSICAL_KEY_STATUS state{};
            if (FAILED(args->get_PhysicalKeyStatus(&state)) || !state.WasKeyDown)
                PostMessageW(window,serverAction,action,static_cast<LPARAM>(serial));
            return S_OK;
        }).Get(),&token));
    ComPtr<ICoreWebView2_4> transferView;
    if (SUCCEEDED(view.As(&transferView))) {
        CHECK(transferView->add_DownloadStarting(Callback<ICoreWebView2DownloadStartingEventHandler>(
            [serial](ICoreWebView2*,ICoreWebView2DownloadStartingEventArgs* args)->HRESULT {
                if (serial!=generation) return args->put_Cancel(TRUE);
                ComPtr<ICoreWebView2DownloadOperation> operation;
                activeDownloads();
                if (SUCCEEDED(args->get_DownloadOperation(&operation)) && operation)
                    downloads.push_back(operation);
                return S_OK;
            }).Get(),&token));
    }
    CHECK(view->add_NavigationStarting(Callback<ICoreWebView2NavigationStartingEventHandler>(
        [serial](ICoreWebView2* sender,ICoreWebView2NavigationStartingEventArgs* args)->HRESULT {
            if (serial!=generation) return args->put_Cancel(TRUE);
            TaskString uri;
            if (FAILED(args->get_Uri(&uri.value)) || !trusted(uri.value))
                return args->put_Cancel(TRUE);
            // Native file saves can outlast the page's download work. Guard reloads
            // without interfering with ordinary navigation, including session lock.
            if (loaded && activeDownloads()) {
                ComPtr<ICoreWebView2NavigationStartingEventArgs3> detail;
                COREWEBVIEW2_NAVIGATION_KIND kind{};
                if (SUCCEEDED(args->QueryInterface(IID_PPV_ARGS(&detail))) &&
                    SUCCEEDED(detail->get_NavigationKind(&kind)) && kind==COREWEBVIEW2_NAVIGATION_KIND_RELOAD) {
                    CHECK(args->put_Cancel(TRUE));
                    sender->ExecuteScript(L"window.dispatchEvent(new Event('harmony-download-busy'))",nullptr);
                }
            }
            return S_OK;
        }).Get(),&token));
    CHECK(view->add_FrameNavigationStarting(Callback<ICoreWebView2NavigationStartingEventHandler>(
        [serial](ICoreWebView2*,ICoreWebView2NavigationStartingEventArgs* args)->HRESULT {
            if (serial!=generation) return args->put_Cancel(TRUE);
            TaskString uri;
            if (FAILED(args->get_Uri(&uri.value)) || !trusted(uri.value)) args->put_Cancel(TRUE);
            return S_OK;
        }).Get(),&token));
    CHECK(view->add_NewWindowRequested(Callback<ICoreWebView2NewWindowRequestedEventHandler>(
        [serial](ICoreWebView2*,ICoreWebView2NewWindowRequestedEventArgs* args)->HRESULT {
            args->put_Handled(TRUE);
            if (serial!=generation) return S_OK;
            BOOL clicked = FALSE;
            TaskString uri;
            if (window && SUCCEEDED(args->get_IsUserInitiated(&clicked)) && clicked &&
                SUCCEEDED(args->get_Uri(&uri.value)) && httpLink(uri.value) && pendingLink.empty()) {
                pendingLink = uri.value;
                PostMessageW(window,openLink,0,0);
            }
            return S_OK;
        }).Get(),&token));
    ComPtr<ICoreWebView2_18> schemes;
    if (SUCCEEDED(view.As(&schemes))) {
        CHECK(schemes->add_LaunchingExternalUriScheme(
            Callback<ICoreWebView2LaunchingExternalUriSchemeEventHandler>(
            [](ICoreWebView2*,ICoreWebView2LaunchingExternalUriSchemeEventArgs* args)->HRESULT {
                return args->put_Cancel(TRUE);
            }).Get(),&token));
    }
    CHECK(view->add_ContainsFullScreenElementChanged(
        Callback<ICoreWebView2ContainsFullScreenElementChangedEventHandler>(
        [serial](ICoreWebView2* sender,IUnknown*)->HRESULT {
            if (!window || serial!=generation) return S_OK;
            BOOL yes = FALSE;
            if (SUCCEEDED(sender->get_ContainsFullScreenElement(&yes))) fullScreen(yes!=FALSE);
            return S_OK;
        }).Get(),&token));
    CHECK(view->add_NavigationCompleted(Callback<ICoreWebView2NavigationCompletedEventHandler>(
        [serial](ICoreWebView2*,ICoreWebView2NavigationCompletedEventArgs* args)->HRESULT {
            if (!window || serial!=generation) return S_OK;
            BOOL ok = FALSE;
            if (SUCCEEDED(args->get_IsSuccess(&ok)) && ok) loaded = true;
            // Download navigations can end as canceled. Leave the active document alone.
            // For an offline startup, WebView2 supplies its own error and reload controls.
            return S_OK;
        }).Get(),&token));
    CHECK(view->add_ProcessFailed(Callback<ICoreWebView2ProcessFailedEventHandler>(
        [serial](ICoreWebView2*,ICoreWebView2ProcessFailedEventArgs* args)->HRESULT {
            if (!window || serial!=generation) return S_OK;
            COREWEBVIEW2_PROCESS_FAILED_KIND kind{};
            if (SUCCEEDED(args->get_ProcessFailedKind(&kind)) &&
                (kind==COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED ||
                 kind==COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED)) reportFailure(E_FAIL);
            return S_OK;
        }).Get(),&token));
    // Keep the standard WebView2 permission prompt, file picker and downloads.
    const auto script=desktopScript();
    if (script.empty()) return E_UNEXPECTED;
    return view->AddScriptToExecuteOnDocumentCreated(script.c_str(),
        Callback<ICoreWebView2AddScriptToExecuteOnDocumentCreatedCompletedHandler>(
        [serial](HRESULT installed,LPCWSTR)->HRESULT {
            if (!window || serial!=generation) return S_OK;
            if (FAILED(installed)) { reportFailure(installed); return S_OK; }
            if (window && view) {
                auto uri=origin+navigationFragment;
                wipe(navigationFragment);
                const HRESULT hr=view->Navigate(uri.c_str());
                wipe(uri);
                if (FAILED(hr)) reportFailure(hr);
            }
            return S_OK;
        }).Get());
}

// Refuse WebView2 policies that redirect different servers into a shared
// user data folder. Compare Windows file identities, including aliased paths.
bool correctProfile(ICoreWebView2Environment* env,const std::wstring& expected) {
    ComPtr<ICoreWebView2Environment7> info;
    TaskString actual;
    if (FAILED(env->QueryInterface(IID_PPV_ARGS(&info))) ||
        FAILED(info->get_UserDataFolder(&actual.value)) || !actual.value) return false;
    auto fileId=[](LPCWSTR directory,BY_HANDLE_FILE_INFORMATION& id) {
        HANDLE h=CreateFileW(directory,FILE_READ_ATTRIBUTES,FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,
            nullptr,OPEN_EXISTING,FILE_FLAG_BACKUP_SEMANTICS,nullptr);
        if (h==INVALID_HANDLE_VALUE) return false;
        const BOOL ok=GetFileInformationByHandle(h,&id);CloseHandle(h);
        return ok!=FALSE;
    };
    BY_HANDLE_FILE_INFORMATION a{},b{};
    return fileId(actual.value,a) && fileId(expected.c_str(),b) &&
        a.dwVolumeSerialNumber==b.dwVolumeSerialNumber &&
        a.nFileIndexLow==b.nFileIndexLow && a.nFileIndexHigh==b.nFileIndexHigh;
}

HRESULT attachView() {
    std::wstring directory=profileBase;
    if (servers.selected!=edition::home) {
        auto id=harmony::serverId(servers.selected);
        if (id.size()!=32) return E_INVALIDARG;
        directory+=L"\\Servers";
        if (!ensureFolder(directory)) return E_ACCESSDENIED;
        directory+=L"\\"+id;
        if (!ensureFolder(directory)) return E_ACCESSDENIED;
    }
    const auto profile=directory+L"\\WebView2";
    if (!ensureFolder(profile)) return E_ACCESSDENIED;
    const auto serial=generation;
    return CreateCoreWebView2EnvironmentWithOptions(nullptr,profile.c_str(),nullptr,
        Callback<ICoreWebView2CreateCoreWebView2EnvironmentCompletedHandler>(
        [serial,profile](HRESULT result,ICoreWebView2Environment* env)->HRESULT {
            if (!window || serial!=generation) return S_OK;
            if (FAILED(result) || !env) { reportFailure(FAILED(result)?result:E_FAIL); return S_OK; }
            if (!correctProfile(env,profile)) {reportFailure(E_ACCESSDENIED);return S_OK;}
            const HRESULT hr=env->CreateCoreWebView2Controller(window,
                Callback<ICoreWebView2CreateCoreWebView2ControllerCompletedHandler>(
                [serial](HRESULT creation,ICoreWebView2Controller* child)->HRESULT {
                    if (!window || serial!=generation) {if (child) child->Close();return S_OK;}
                    if (FAILED(creation) || !child) { reportFailure(FAILED(creation)?creation:E_FAIL); return S_OK; }
                    controller=child;
                    HRESULT setup=child->get_CoreWebView2(&view);
                    if (SUCCEEDED(setup) && view) setup=configure();
                    if (FAILED(setup) || !view) {reportFailure(FAILED(setup)?setup:E_FAIL);return S_OK;}
                    fit();
                    if (GetForegroundWindow()==window && !editing)
                        controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
                    return S_OK;
                }).Get());
            if (FAILED(hr)) reportFailure(hr);
            return S_OK;
        }).Get());
}

void beginView() {
    failed=false; loaded=false;
    origin=servers.selected+L"/";
    fit();
    const HRESULT hr=attachView();
    if (FAILED(hr)) reportFailure(hr);
}

#undef CHECK

LRESULT CALLBACK windowProc(HWND hwnd, UINT message, WPARAM w, LPARAM l) {
    switch (message) {
    case WM_DRAWITEM:
        if (l && serverBar.draw(*reinterpret_cast<DRAWITEMSTRUCT*>(l))) return TRUE;
        break;
    case WM_MEASUREITEM:
        if (l && serverBar.measureMenu(*reinterpret_cast<MEASUREITEMSTRUCT*>(l))) return TRUE;
        break;
    case WM_COMMAND:
        if (HIWORD(w)!=BN_CLICKED || LOWORD(w)<desktop::serversButton || LOWORD(w)>desktop::tab2) break;
        handleServerAction(LOWORD(w));
        return 0;
    case serverAction:
        if (static_cast<UINT_PTR>(l)==generation) handleServerAction(static_cast<UINT>(w));
        return 0;
    case WM_PAINT: {
        PAINTSTRUCT ps{};
        HDC dc=BeginPaint(hwnd,&ps);
        RECT area{};
        GetClientRect(hwnd,&area);
        FillRect(dc,&area,brush);
        serverBar.paintBand(dc,area);
        if (!controller) {
            const auto side=MulDiv(52,GetDpiForWindow(hwnd),96);
            DrawIconEx(dc,(area.right-side)/2,(area.bottom-side)/2,
                reinterpret_cast<HICON>(GetClassLongPtrW(hwnd,GCLP_HICON)),side,side,0,nullptr,DI_NORMAL);
        }
        if (failed && !controller) {
            area.top=(area.bottom-area.top)/2+MulDiv(44,GetDpiForWindow(hwnd),96);
            area.left+=16;area.right-=16;
            SetTextColor(dc,RGB(231,230,240));SetBkMode(dc,TRANSPARENT);
            auto prev=SelectObject(dc,GetStockObject(DEFAULT_GUI_FONT));
            DrawTextW(dc,L"Harmony couldn’t open this profile.\nChoose Servers to reconnect or switch.",-1,&area,DT_CENTER|DT_WORDBREAK);
            SelectObject(dc,prev);
        }
        EndPaint(hwnd,&ps);
        return 0;
    }
    case WM_ERASEBKGND: return 1;
    case WM_SIZE: fit(); return 0;
    case WM_GETMINMAXINFO: {
        auto* mm=reinterpret_cast<MINMAXINFO*>(l);
        UINT dpi=GetDpiForWindow(hwnd);
        mm->ptMinTrackSize={MulDiv(380,dpi,96),MulDiv(460,dpi,96)};
        return 0;
    }
    case WM_DPICHANGED: {
        const auto& target=*reinterpret_cast<RECT*>(l);
        SetWindowPos(hwnd,nullptr,target.left,target.top,target.right-target.left,
                     target.bottom-target.top,SWP_NOZORDER|SWP_NOACTIVATE);
        fit();
        return 0;
    }
    case WM_MOVE:
    case WM_MOVING:
        if (controller) controller->NotifyParentWindowPositionChanged();
        break;
    case WM_SETFOCUS:
        if (!IsIconic(hwnd)) {
            if (controller) controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
            else if (HWND first=GetDlgItem(hwnd,desktop::serversButton)) SetFocus(first);
        }
        return 0;
    case WM_CLOSE:
        if (!editing) requestClose();
        return 0;
    case WM_TIMER:
        if (!pendingClose || w!=pendingClose) break;
        KillTimer(hwnd,w);
        PostMessageW(hwnd,closeResult,w,3);
        return 0;
    case closeResult:
        finishClose(hwnd,w,l);
        return 0;
    case openLink: {
        std::wstring link;
        link.swap(pendingLink);
        if (httpLink(link.c_str())) ShellExecuteW(hwnd,L"open",link.c_str(),nullptr,nullptr,SW_SHOWNORMAL);
        return 0;
    }
    case appError:
        if (static_cast<UINT_PTR>(l)!=generation) return 0;
        if (static_cast<HRESULT>(w)==HRESULT_FROM_WIN32(ERROR_FILE_NOT_FOUND)) {
            if (MessageBoxW(hwnd,L"Harmony requires Microsoft Edge WebView2. Open the official runtime download page?",
                title,MB_ICONINFORMATION|MB_YESNO)==IDYES)
                ShellExecuteW(hwnd,L"open",L"https://developer.microsoft.com/microsoft-edge/webview2/",nullptr,nullptr,SW_SHOWNORMAL);
            DestroyWindow(hwnd);return 0;
        }
        detach();
        fit();
        if (GetForegroundWindow()==hwnd) SetFocus(GetDlgItem(hwnd,desktop::serversButton));
        InvalidateRect(hwnd,nullptr,FALSE);
        return 0;
    case WM_DESTROY:
        RemovePropW(hwnd,releaseMarker);
        if (pendingClose) KillTimer(hwnd,pendingClose);
        window=nullptr;
        discardDestination();
        detach();
        serverBar.destroy();
        PostQuitMessage(failed?1:0);
        return 0;
    }
    return DefWindowProcW(hwnd,message,w,l);
}

int run(HINSTANCE instance,int show) {
    if (!initServers()) {
        MessageBoxW(nullptr,L"Harmony could not open its local profile folder. Check its permissions and try again.",title,MB_ICONERROR);
        return 1;
    }
    SetCurrentProcessExplicitAppUserModelID(appClass);
    brush=CreateSolidBrush(background);
    WNDCLASSEXW wc{sizeof(WNDCLASSEXW)};
    wc.hInstance=instance;
    wc.lpszClassName=appClass;
    wc.lpfnWndProc=windowProc;
    wc.hCursor=LoadCursorW(nullptr,IDC_ARROW);
    wc.hbrBackground=brush;
    wc.hIcon=LoadIconW(instance,MAKEINTRESOURCEW(101));
    wc.hIconSm=static_cast<HICON>(LoadImageW(instance,MAKEINTRESOURCEW(101),IMAGE_ICON,
        GetSystemMetrics(SM_CXSMICON),GetSystemMetrics(SM_CYSMICON),LR_SHARED));
    if (!RegisterClassExW(&wc)) return 1;
    RECT area{};
    SystemParametersInfoW(SPI_GETWORKAREA,0,&area,0);
    const auto dpi=GetDpiForSystem();
    const int width=std::min<int>(area.right-area.left,MulDiv(1220,dpi,96));
    const int height=std::min<int>(area.bottom-area.top,MulDiv(840,dpi,96));
    window=CreateWindowExW(WS_EX_APPWINDOW,appClass,title,WS_OVERLAPPEDWINDOW|WS_CLIPCHILDREN,
        (area.left+area.right-width)/2,(area.top+area.bottom-height)/2,width,height,
        nullptr,nullptr,instance,nullptr);
    if (!window) return 1;
    SetPropW(window,releaseMarker,window);
    if (!serverBar.create(window,servers)) {DestroyWindow(window);return 1;}
    const BOOL dark=TRUE;
    DwmSetWindowAttribute(window,20,&dark,sizeof(dark));
    ShowWindow(window,show);
    UpdateWindow(window);
    if (!configOK) MessageBoxW(window,L"Harmony could not read the local server list. The file is untouched. Only built-in servers are available until the list is restored.",title,MB_ICONWARNING);
    beginView();
    MSG message{};
    int result;
    while ((result=GetMessageW(&message,nullptr,0,0))>0) {
        if (message.message==WM_KEYDOWN && (serverBar.buttonFocused() || GetFocus()==window)) {
            const auto key=static_cast<UINT>(message.wParam);
            const auto action=shortcut(key);
            if (action || key==VK_RETURN || key==VK_DOWN) {
                if (!(message.lParam & (1L<<30)))
                    handleServerAction(action?action:key==VK_DOWN?desktop::serversButton:static_cast<UINT>(GetDlgCtrlID(GetFocus())));
                continue;
            }
            if (key==VK_ESCAPE && controller) {controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);continue;}
            if (key==VK_TAB || key==VK_LEFT || key==VK_RIGHT) {
                serverBar.cycle(key==VK_LEFT || (key==VK_TAB && (GetKeyState(VK_SHIFT)&0x8000)));continue;
            }
        }
        TranslateMessage(&message);
        DispatchMessageW(&message);
    }
    UnregisterClassW(appClass,instance);
    DeleteObject(brush);
    return result<0?1:static_cast<int>(message.wParam);
}
} // namespace

int WINAPI wWinMain(HINSTANCE instance,HINSTANCE,LPWSTR command,int show) {
    if (wcscmp(command,L"--check")==0) return checkServer();
    const auto lockName=std::wstring(L"Local\\")+appClass;
    HANDLE singleton=CreateMutexW(nullptr,FALSE,lockName.c_str());
    if (singleton && GetLastError()==ERROR_ALREADY_EXISTS) {
        for (int i=0;i<40;++i) {
            if (auto existing=FindWindowW(appClass,nullptr)) {
                if (IsIconic(existing)) ShowWindowAsync(existing,SW_RESTORE);
                SetForegroundWindow(existing);
                if (GetPropW(existing,releaseMarker)!=existing && IsWindow(existing)) {
                    MessageBoxW(nullptr,L"A different version of Harmony is still running. Save your drafts and finish calls or transfers. Close the open window and start this copy again to use Harmony " TEXT(HARMONY_RELEASE) L".",title,MB_OK|MB_ICONINFORMATION|MB_SETFOREGROUND);
                }
                CloseHandle(singleton);
                return 0;
            }
            Sleep(50);
        }
        CloseHandle(singleton);
        return 1;
    }
    if (FAILED(OleInitialize(nullptr))) return 1;
    const int result=run(instance,show);
    OleUninitialize();
    if (singleton) CloseHandle(singleton);
    return result;
}
