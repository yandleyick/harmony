#pragma once
#include "ServerStore.h"
#include <dwmapi.h>

namespace harmony {
namespace server_dialog {

// Empty standard dialog resource. Native controls give the form its normal
// keyboard navigation, edit commands, accessibility and modal message loop.
struct alignas(DWORD) Form {
    DLGTEMPLATE dialog{WS_POPUP | WS_CAPTION | WS_SYSMENU | WS_CLIPCHILDREN |
                      DS_MODALFRAME | DS_CENTER, 0, 0, 0, 0, 240, 180};
    WORD menu = 0, windowClass = 0, title = 0;
};

enum : int {
    address = 4101, name, preview, status, heading, trust,
    addressLabel, nameLabel, previewLabel
};

struct State {
    const std::vector<Server>& servers;
    Server choice;
    std::wstring fragment, draft;
    bool editing, updating = true, duplicate = false, showError = false;
    int invalid = 0, dpi = 96, extraLines = 0;
    HWND dialog = nullptr;
    RECT addressBox{}, nameBox{}, previewBox{};
    static constexpr COLORREF canvas = RGB(21,21,27), panel = RGB(29,29,37),
        ink = RGB(245,244,252), muted = RGB(185,183,201), line = RGB(65,64,79),
        accent = RGB(188,168,255), mint = RGB(85,229,195), error = RGB(255,156,169);
    HBRUSH background = CreateSolidBrush(canvas), surface = CreateSolidBrush(panel);
    HFONT titleFont = nullptr, fieldFont = nullptr, labelFont = nullptr, bodyFont = nullptr;

    State(const std::vector<Server>& list, const Server& initial, bool rename)
        : servers(list), choice(rename ? initial : Server{}), editing(rename) {}
    ~State() {
        for (auto font : {titleFont, fieldFont, labelFont, bodyFont}) DeleteObject(font);
        DeleteObject(surface);
        DeleteObject(background);
    }

    HWND item(int id) const { return GetDlgItem(dialog, id); }
    int px(int units) const { return MulDiv(units, dpi, 96); }
    std::wstring text(int id) const {
        HWND field = item(id);
        const int size = GetWindowTextLengthW(field) + 1;
        std::wstring value(size, L'\0');
        value.resize(GetWindowTextW(field, value.data(), size));
        return value;
    }
    void show(int id, const std::wstring& value) const {
        if (text(id) != value) SetDlgItemTextW(dialog, id, value.c_str());
    }

    // Revalidate on confirmation. The name is a local label and is never
    // consulted when deciding which server or profile will be opened.
    bool validate(bool submit) {
        if (updating) return false;
        updating = true;
        std::wstring raw = editing ? choice.origin : text(address);
        std::wstring origin, destination, problem;
        bool valid = parseServer(raw, origin, destination, problem);
        if (editing) valid = valid && origin == raw && destination.empty();
        const auto saved = std::find_if(servers.begin(), servers.end(),
            [&](const Server& entry) { return !editing && valid && entry.origin == origin; });
        const bool known = saved != servers.end();
        if (known != duplicate) {
            if (known) draft = text(name);
            SendDlgItemMessageW(dialog, name, EM_SETREADONLY, known, 0);
            if (!known) show(name, draft);
            duplicate = known;
        }
        if (known) show(name, saved->name);
        show(nameLabel, known ? L"Saved &name" : L"Display &name (optional)");
        show(IDOK, editing ? L"Save name" : known ? L"Open server" : L"Save && open");

        std::wstring label = text(name);
        if (valid && !known && store::trim(label).empty()) {
            label = origin.substr(origin.find(L"://") + 3);
            if (label.size() > 48) label = L"My server";
        }
        invalid = valid ? 0 : address;
        std::wstring checked;
        if (valid && !known && !serverName(label, checked, problem)) invalid = name;
        if (raw.empty() && !submit) problem.clear();
        showError = !problem.empty();

        show(preview, valid ? origin : raw.empty() ? L"Try chat.example.org or paste an HTTPS link."
                                                 : L"Check the server address above.");
        show(previewLabel, editing ? L"Server address" : known ? L"Already saved" :
            destination == L"#join" ? L"Public join link" :
            !destination.empty() ? L"Invitation link" : L"Server to open");
        if (showError) show(status, problem);
        else if (known) show(status, destination == L"#join" ?
            L"Open the saved server's join page. Its name will stay the same." :
            !destination.empty() ? L"Use this invitation on the saved server without renaming it." :
            L"This server is already in your list. Its name will stay the same.");
        else if (editing) show(status, L"Leave the name blank to restore the default name.");
        else show(status, L"Your server list saves the name and address only.");
        fitPreview();
        InvalidateRect(dialog, nullptr, FALSE);
        InvalidateRect(item(status), nullptr, FALSE);
        InvalidateRect(item(previewLabel), nullptr, FALSE);
        updating = false;
        if (!submit) return false;
        if (invalid) {
            SetFocus(item(invalid));
            return false;
        }
        choice = known ? *saved : Server{std::move(checked), std::move(origin), false};
        fragment = std::move(destination);
        return true;
    }

    bool create(int id, PCWSTR type, PCWSTR caption, DWORD flags) const {
        return CreateWindowExW(0, type, caption, flags | WS_CHILD | WS_VISIBLE,
            0, 0, 0, 0, dialog, reinterpret_cast<HMENU>(static_cast<INT_PTR>(id)),
            GetModuleHandleW(nullptr), nullptr) != nullptr;
    }
    bool init(HWND window) {
        dialog = window;
        BOOL dark = TRUE;
        DwmSetWindowAttribute(dialog, 20, &dark, sizeof dark);
        DwmSetWindowAttribute(dialog, 35, &canvas, sizeof canvas);
        SetWindowTextW(dialog, L"Harmony");
        constexpr DWORD input = WS_TABSTOP | ES_AUTOHSCROLL;
        if (!create(heading, L"STATIC", editing ? L"Rename server" : L"Add a server", 0) ||
            !create(trust, L"STATIC", editing ? L"This name appears only on this device."
                                             : L"Only open servers you trust.", 0) ||
            (!editing && (!create(addressLabel, L"STATIC", L"&Server address or invite link", 0) ||
                          !create(address, L"EDIT", L"", input))) ||
            !create(nameLabel, L"STATIC", L"", 0) ||
            !create(name, L"EDIT", choice.name.c_str(), input) ||
            !create(previewLabel, L"STATIC", L"", 0) ||
            !create(preview, L"EDIT", L"", WS_TABSTOP | ES_READONLY | ES_MULTILINE | ES_AUTOVSCROLL) ||
            !create(status, L"STATIC", L"", SS_NOPREFIX) ||
            !create(IDCANCEL, L"BUTTON", L"Cancel", WS_TABSTOP | BS_OWNERDRAW) ||
            !create(IDOK, L"BUTTON", L"", WS_TABSTOP | BS_OWNERDRAW)) return false;
        // Leave headroom beyond both limits so a pasted value that is too
        // long is rejected by the parser instead of silently cut to size.
        for (int id : {address, name})
            if (item(id)) SendDlgItemMessageW(dialog, id, EM_SETLIMITTEXT, 32767, 0);
        SendMessageW(dialog, DM_SETDEFID, IDOK, 0);
        layout(GetDpiForWindow(dialog), nullptr);
        updating = false;
        validate(false);
        const HWND first = item(editing ? name : address);
        SetFocus(first);
        SendMessageW(first, EM_SETSEL, 0, -1);
        return true;
    }

    HFONT font(int size, int weight) const {
        return CreateFontW(-px(size), 0, 0, 0, weight, FALSE, FALSE, FALSE, DEFAULT_CHARSET,
            OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS, CLEARTYPE_QUALITY, DEFAULT_PITCH, L"Segoe UI");
    }
    void place(int id, HFONT type, int x, int y, int w, int h) const {
        SendDlgItemMessageW(dialog, id, WM_SETFONT, reinterpret_cast<WPARAM>(type), FALSE);
        SetWindowPos(item(id), nullptr, x, y, w, h, SWP_NOACTIVATE | SWP_NOZORDER);
    }
    // Grow to show every part of a long host, especially its final labels.
    void fitPreview() {
        const int lines = static_cast<int>(SendDlgItemMessageW(dialog, preview, EM_GETLINECOUNT, 0, 0));
        const int extra = std::max(0, lines - 2);
        if (extra == extraLines) return;
        extraLines = extra;
        RECT current{};
        GetWindowRect(dialog, &current);
        layout(GetDpiForWindow(dialog), &current);
    }
    void layout(int targetDpi, const RECT* suggested) {
        RECT anchor{};
        if (suggested) anchor = *suggested;
        else if (!GetWindowRect(GetWindow(dialog, GW_OWNER), &anchor)) GetWindowRect(dialog, &anchor);
        MONITORINFO info{sizeof(info)};
        GetMonitorInfoW(MonitorFromRect(&anchor, MONITOR_DEFAULTTONEAREST), &info);
        const RECT work = info.rcWork;
        RECT frame{};
        AdjustWindowRectExForDpi(&frame, GetWindowLongW(dialog, GWL_STYLE), FALSE,
            GetWindowLongW(dialog, GWL_EXSTYLE), targetDpi);
        const int borderX = frame.right - frame.left, borderY = frame.bottom - frame.top;
        const int maxW = work.right - work.left - borderX;
        const int maxH = work.bottom - work.top - borderY;
        const int extra = 21 * extraLines;
        const int height = (editing ? 384 : 470) + extra;
        dpi = std::max(1, std::min({targetDpi, maxH * 96 / height, maxW * 96 / 385}));
        const int w = std::min(px(504), maxW), h = px(height);
        const int x = std::clamp<int>((anchor.left + anchor.right - w - borderX) / 2,
            work.left, work.right - w - borderX);
        const int y = std::clamp<int>((anchor.top + anchor.bottom - h - borderY) / 2,
            work.top, work.bottom - h - borderY);
        SetWindowPos(dialog, nullptr, x, y, w + borderX, h + borderY, SWP_NOACTIVATE | SWP_NOZORDER);

        const auto old = {titleFont, fieldFont, labelFont, bodyFont};
        titleFont = font(23, FW_SEMIBOLD);
        fieldFont = font(16, FW_NORMAL);
        labelFont = font(14, FW_SEMIBOLD);
        bodyFont = font(14, FW_NORMAL);
        const int margin = px(24), span = w - 2 * margin;
        place(heading, titleFont, px(86), px(18), span - px(62), px(32));
        place(trust, bodyFont, px(86), px(50), span - px(62), px(22));
        const auto field = [&](int id, int caption, int top, RECT& box) {
            place(caption, labelFont, margin, px(top), span, px(21));
            box = {margin, px(top + 25), w - margin, px(top + 69)};
            place(id, fieldFont, margin + px(12), px(top + 36), span - px(24), px(23));
        };
        if (!editing) field(address, addressLabel, 89, addressBox);
        field(name, nameLabel, editing ? 89 : 175, nameBox);

        const int top = height - 207 - extra;
        previewBox = {margin, px(top), w - margin, px(top + 81 + extra)};
        place(previewLabel, labelFont, margin + px(14), px(top + 9), span - px(28), px(21));
        place(preview, bodyFont, margin + px(14), px(top + 32), span - px(28), px(42 + extra));
        place(status, bodyFont, margin, px(top + 91 + extra), span, px(48));
        place(IDCANCEL, labelFont, w - margin - px(258), px(height - 66), px(105), px(42));
        place(IDOK, labelFont, w - margin - px(142), px(height - 66), px(142), px(42));
        for (auto handle : old) if (handle) DeleteObject(handle);
        RedrawWindow(dialog, nullptr, nullptr, RDW_INVALIDATE | RDW_ALLCHILDREN);
    }

    void rounded(HDC dc, RECT r, COLORREF color, int radius = 10) const {
        SetDCBrushColor(dc, color);
        RoundRect(dc, r.left, r.top, r.right, r.bottom, px(2 * radius), px(2 * radius));
    }
    void paint(HDC dc) const {
        RECT r{};
        GetClientRect(dialog, &r);
        FillRect(dc, &r, background);
        const int old = SaveDC(dc);
        SelectObject(dc, GetStockObject(DC_BRUSH));
        SelectObject(dc, GetStockObject(NULL_PEN));
        rounded(dc, {px(24), px(23), px(70), px(69)}, RGB(52,45,74), 13);
        for (int y : {36, 48}) {
            rounded(dc, {px(35), px(y), px(59), px(y + 9)}, accent, 3);
            rounded(dc, {px(37), px(y + 2), px(57), px(y + 7)}, canvas, 1);
            rounded(dc, {px(39), px(y + 2), px(43), px(y + 7)}, mint, 1);
        }
        const auto box = [&](int id, RECT rect) {
            const bool focused = item(id) == GetFocus();
            const bool bad = id == invalid && showError;
            rounded(dc, rect, bad ? error : focused ? accent : line);
            const int edge = focused ? px(2) : 1;
            InflateRect(&rect, -edge, -edge);
            rounded(dc, rect, panel, 9);
        };
        if (!editing) box(address, addressBox);
        box(name, nameBox);
        box(preview, previewBox);
        RestoreDC(dc, old);
    }
    void button(const DRAWITEMSTRUCT& draw) const {
        const HDC dc = draw.hDC;
        const int old = SaveDC(dc);
        SelectObject(dc, GetStockObject(DC_BRUSH));
        SelectObject(dc, GetStockObject(NULL_PEN));
        RECT rect = draw.rcItem;
        const bool primary = draw.CtlID == IDOK;
        const bool down = (draw.itemState & ODS_SELECTED) != 0;
        if (draw.itemState & ODS_FOCUS) {
            rounded(dc, rect, mint);
            InflateRect(&rect, -px(2), -px(2));
            rounded(dc, rect, canvas, 9);
            InflateRect(&rect, -px(2), -px(2));
        }
        rounded(dc, rect, primary ? (down ? RGB(160,139,231) : accent)
                                  : (down ? line : RGB(44,43,56)), 8);
        SelectObject(dc, labelFont);
        SetTextColor(dc, primary ? RGB(30,23,49) : ink);
        SetBkMode(dc, TRANSPARENT);
        const auto caption = text(draw.CtlID);
        DrawTextW(dc, caption.c_str(), -1, &rect, DT_CENTER | DT_SINGLELINE | DT_VCENTER | DT_HIDEPREFIX);
        RestoreDC(dc, old);
    }
    INT_PTR colors(HDC dc, HWND control) const {
        const int id = GetDlgCtrlID(control);
        const bool card = id == address || id == name || id == preview || id == previewLabel;
        COLORREF color = ink;
        if (id == trust || id == status) color = muted;
        if (id == status && showError) color = error;
        if (id == previewLabel) color = invalid == address ? muted : mint;
        SetTextColor(dc, color);
        SetBkColor(dc, card ? panel : canvas);
        return reinterpret_cast<INT_PTR>(card ? surface : background);
    }

    static INT_PTR CALLBACK procedure(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
        if (msg == WM_INITDIALOG) {
            SetWindowLongPtrW(hwnd, DWLP_USER, lp);
            if (!reinterpret_cast<State*>(lp)->init(hwnd)) EndDialog(hwnd, -1);
            return FALSE; // init selected the first editable field
        }
        auto self = reinterpret_cast<State*>(GetWindowLongPtrW(hwnd, DWLP_USER));
        if (!self) return FALSE;
        switch (msg) {
        case WM_COMMAND: {
            const int id = LOWORD(wp), event = HIWORD(wp);
            // Enter triggers the default ID even on an owner-drawn Cancel.
            if (id == IDCANCEL || (id == IDOK && GetFocus() == self->item(IDCANCEL)))
                EndDialog(hwnd, IDCANCEL);
            else if (id == IDOK) {
                if (self->validate(true)) EndDialog(hwnd, IDOK);
            } else if ((id == address || id == name) && event == EN_UPDATE) {
                // Mask pasted invitations and credentials before the edit
                // paints. Only the canonical destination is shown below.
                const auto value = self->text(id);
                const bool hide = id == address ? value.find_first_of(L"#?@") != value.npos :
                    value.find(L"#invite=") != value.npos;
                const WPARAM mask = hide ? 0x2022 : 0;
                if (SendMessageW(self->item(id), EM_GETPASSWORDCHAR, 0, 0) != static_cast<LRESULT>(mask))
                    SendMessageW(self->item(id), EM_SETPASSWORDCHAR, mask, 0);
            } else if ((id == address || id == name) && event == EN_CHANGE)
                self->validate(false);
            else if (event == EN_SETFOCUS || event == EN_KILLFOCUS)
                InvalidateRect(hwnd, nullptr, FALSE);
            return TRUE;
        }
        case WM_LBUTTONDOWN: {
            POINT p{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
            if (PtInRect(&self->nameBox, p)) SetFocus(self->item(name));
            if (PtInRect(&self->addressBox, p)) SetFocus(self->item(address));
            if (PtInRect(&self->previewBox, p)) SetFocus(self->item(preview));
            return TRUE;
        }
        case WM_DPICHANGED:
            self->layout(HIWORD(wp), reinterpret_cast<RECT*>(lp));
            self->fitPreview();
            return TRUE;
        case WM_ERASEBKGND:
            return TRUE;
        case WM_PAINT: {
            PAINTSTRUCT paintInfo{};
            self->paint(BeginPaint(hwnd, &paintInfo));
            EndPaint(hwnd, &paintInfo);
            return TRUE;
        }
        case WM_CTLCOLORSTATIC: case WM_CTLCOLOREDIT:
            return self->colors(reinterpret_cast<HDC>(wp), reinterpret_cast<HWND>(lp));
        case WM_DRAWITEM:
            self->button(*reinterpret_cast<DRAWITEMSTRUCT*>(lp));
            return TRUE;
        case WM_CLOSE:
            EndDialog(hwnd, IDCANCEL);
            return TRUE;
        }
        return FALSE;
    }
};
} // namespace server_dialog

inline bool editServer(HWND owner, const std::vector<Server>& servers, Server& result,
                       std::wstring& fragment, bool editing = false) {
    if (editing && (result.pinned || std::none_of(servers.begin(), servers.end(),
            [&](const Server& entry) { return !entry.pinned && entry.origin == result.origin; })))
        return false;
    server_dialog::State state(servers, result, editing);
    server_dialog::Form form;
    if (DialogBoxIndirectParamW(GetModuleHandleW(nullptr), &form.dialog, owner,
            server_dialog::State::procedure, reinterpret_cast<LPARAM>(&state)) != IDOK) return false;
    result = std::move(state.choice);
    fragment = std::move(state.fragment);
    return true;
}

} // namespace harmony
