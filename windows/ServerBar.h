#pragma once
#include "ServerStore.h"
#include <array>
#include <algorithm>
#include <windowsx.h>

// Native controls stay outside the page. They continue to work while the
// selected server is unreachable, at the sign-in screen, and during startup.
namespace desktop {
using harmony::Server;
using harmony::ServerList;
enum : UINT {
    serversButton=2500, addButton, tab0, tab1, tab2, addressLabel,
    reconnectCmd, renameCmd, removeCmd, releaseCmd, addressCmd, chooseBase=2600
};
inline size_t indexOf(const ServerList& list,const std::wstring& origin) {
    const auto found=std::find_if(list.entries.begin(),list.entries.end(),
        [&](const auto& s){ return s.origin==origin; });
    return static_cast<size_t>(found-list.entries.begin());
}
inline std::wstring labelFor(const std::wstring& origin) {
    if (origin==L"https://harmony.yandleyick.com") return L"Harmony Main";
    const auto host=origin.substr(origin.find(L"://")+3);
    return host.size()<=48 ? host : L"My server";
}

class ServerBar {
    HWND host=nullptr, menuButton=nullptr, add=nullptr, address=nullptr;
    std::array<HWND,3> tabs{};
    std::array<size_t,3> mapping{};
    const ServerList* data=nullptr;
    HFONT strong=nullptr, normal=nullptr, captionFont=nullptr;
    int dpi=96, height=0;
    static constexpr COLORREF plane=RGB(22,22,29), panel=RGB(32,32,42),
        line=RGB(55,54,67), accent=RGB(193,174,255), white=RGB(244,243,250),
        muted=RGB(177,176,194), soft=RGB(53,46,75), mint=RGB(93,228,195);
    int px(int value) const {return MulDiv(value,dpi,96);}
    HFONT font(int size,int weight) const {
        return CreateFontW(-px(size),0,0,0,weight,FALSE,FALSE,FALSE,DEFAULT_CHARSET,
            OUT_DEFAULT_PRECIS,CLIP_DEFAULT_PRECIS,CLEARTYPE_QUALITY,DEFAULT_PITCH,L"Segoe UI");
    }
    void freeFonts() {
        if (strong) DeleteObject(strong);
        if (normal) DeleteObject(normal);
        if (captionFont) DeleteObject(captionFont);
        strong=normal=captionFont=nullptr;
    }
    void refreshFonts() {
        freeFonts();
        strong=font(14,FW_SEMIBOLD);
        normal=font(14,FW_NORMAL);
        captionFont=font(13,FW_NORMAL);
        for (HWND child : {menuButton,add,address,tabs[0],tabs[1],tabs[2]})
            if (child) SendMessageW(child,WM_SETFONT,reinterpret_cast<WPARAM>(strong),FALSE);
    }
    static void paint(HDC dc,const RECT& rect,COLORREF color) {
        SetDCBrushColor(dc,color);
        FillRect(dc,&rect,static_cast<HBRUSH>(GetStockObject(DC_BRUSH)));
    }
    void pill(HDC dc,RECT area,COLORREF color,COLORREF edge) const {
        SetDCBrushColor(dc,color);
        SetDCPenColor(dc,edge);
        auto b=SelectObject(dc,GetStockObject(DC_BRUSH));
        auto p=SelectObject(dc,GetStockObject(DC_PEN));
        RoundRect(dc,area.left,area.top,area.right,area.bottom,px(15),px(15));
        SelectObject(dc,p); SelectObject(dc,b);
    }
    void text(HDC dc,RECT rect,const std::wstring& word,HFONT f,COLORREF color,
              UINT align=DT_LEFT) const {
        auto before=SelectObject(dc,f);
        SetBkMode(dc,TRANSPARENT);
        SetTextColor(dc,color);
        DrawTextW(dc,word.c_str(),static_cast<int>(word.size()),&rect,
            DT_NOPREFIX|DT_VCENTER|DT_SINGLELINE|DT_END_ELLIPSIS|align);
        SelectObject(dc,before);
    }
    int measure(const std::wstring& word) const {
        HDC dc=GetDC(host); if (!dc) return px(100);
        auto before=SelectObject(dc,strong);
        SIZE s{};
        GetTextExtentPoint32W(dc,word.c_str(),static_cast<int>(word.size()),&s);
        SelectObject(dc,before); ReleaseDC(host,dc);
        return s.cx;
    }
    void icon(HDC dc,int x,int y,COLORREF color,bool plus) const {
        auto pen=CreatePen(PS_SOLID,px(2),color);
        auto prev=SelectObject(dc,pen);
        if (plus) {
            MoveToEx(dc,x-px(5),y,nullptr); LineTo(dc,x+px(5)+1,y);
            MoveToEx(dc,x,y-px(5),nullptr); LineTo(dc,x,y+px(5)+1);
        } else {
            MoveToEx(dc,x-px(4),y-px(2),nullptr); LineTo(dc,x,y+px(2));
            LineTo(dc,x+px(4),y-px(2));
        }
        SelectObject(dc,prev); DeleteObject(pen);
    }
    static void place(HWND child,int x,int y,int width,int h) {
        SetWindowPos(child,nullptr,x,y,width,h,SWP_NOZORDER|SWP_NOACTIVATE|SWP_SHOWWINDOW);
    }
    void controlsText() {
        const auto& active=data->entries[indexOf(*data,data->selected)];
        SetWindowTextW(address,active.origin.c_str());
        for (size_t i=0;i<tabs.size();++i) {
            const auto id=mapping[i];
            SetWindowTextW(tabs[i],id<data->entries.size()?data->entries[id].name.c_str():L"");
        }
    }
    static bool push(HMENU menu,UINT id,const std::wstring& title) {
        MENUITEMINFOW item{sizeof(item)};
        item.fMask=MIIM_ID|MIIM_STRING|MIIM_FTYPE|MIIM_DATA;
        item.fType=MFT_OWNERDRAW;
        item.wID=id;
        item.dwTypeData=const_cast<LPWSTR>(title.c_str());
        item.dwItemData=id;
        return InsertMenuItemW(menu,static_cast<UINT>(-1),TRUE,&item)!=FALSE;
    }
    static std::wstring action(UINT id) {
        switch (id) {
        case addButton: return L"Add server";
        case renameCmd: return L"Rename this server";
        case removeCmd: return L"Remove from list";
        case reconnectCmd: return L"Reconnect";
        case addressCmd: return L"Show full address";
        case releaseCmd: return L"Desktop releases on GitHub";
        default: return L"";
        }
    }
    void drawMenu(const DRAWITEMSTRUCT& item) const {
        const auto id=item.itemID;
        const HDC dc=item.hDC;
        RECT r=item.rcItem;
        const bool hover=(item.itemState&ODS_SELECTED)!=0;
        paint(dc,r,panel);
        if (hover) {
            auto box=r; InflateRect(&box,-px(5),-px(1));
            pill(dc,box,soft,soft);
        }
        const int mid=(r.top+r.bottom)/2;
        if (id>=chooseBase && id-chooseBase<data->entries.size()) {
            const auto index=id-chooseBase;
            const auto& s=data->entries[index];
            const bool selected=s.origin==data->selected;
            if (selected) {
                RECT mark{px(10),mid-px(12),px(13),mid+px(12)};
                paint(dc,mark,mint);
            }
            if (index<9) {
                RECT key=r; key.left=key.right-px(75); key.right-=px(15);
                text(dc,key,L"Ctrl+"+std::to_wstring(index+1),captionFont,muted,DT_RIGHT);
            }
            r.left+=px(22); r.right-=px(80);
            auto t=r; t.bottom=mid+px(2); t.top+=px(4);
            text(dc,t,s.name,strong,selected?mint:white);
            t=r; t.top=mid; t.bottom-=px(4);
            text(dc,t,s.origin,captionFont,muted);
        } else {
            r.left+=px(22);r.right-=px(15);
            if (id==addButton) {
                text(dc,r,L"Ctrl+Shift+A",captionFont,muted,DT_RIGHT);
                r.right-=px(90);
            }
            text(dc,r,action(id),id==addButton?strong:normal,
                id==addButton?accent:id==removeCmd?RGB(255,166,163):white);
        }
    }
public:
    bool create(HWND parent,const ServerList& list) {
        host=parent; data=&list; dpi=static_cast<int>(GetDpiForWindow(host));
        auto button=[&](UINT id,LPCWSTR name) {
            return CreateWindowExW(0,L"BUTTON",name,WS_CHILD|BS_OWNERDRAW|WS_TABSTOP,
                0,0,0,0,host,reinterpret_cast<HMENU>(static_cast<UINT_PTR>(id)),GetModuleHandleW(nullptr),nullptr);
        };
        menuButton=button(serversButton,L"Servers");
        for (UINT i=0;i<tabs.size();++i) tabs[i]=button(tab0+i,L"");
        add=button(addButton,L"Add server");
        address=CreateWindowExW(0,L"STATIC",L"",WS_CHILD|SS_OWNERDRAW,0,0,0,0,host,
            reinterpret_cast<HMENU>(static_cast<UINT_PTR>(addressLabel)),GetModuleHandleW(nullptr),nullptr);
        if (!menuButton || !tabs[0] || !tabs[1] || !tabs[2] || !add || !address) return false;
        refreshFonts();
        return true;
    }
    void destroy() { freeFonts();host=nullptr; }
    int top() const {return height;}
    int layout(bool full) {
        if (!host || !menuButton || !data || data->entries.empty()) return 0;
        if (full) {
            for (HWND child : {menuButton,add,address,tabs[0],tabs[1],tabs[2]}) ShowWindow(child,SW_HIDE);
            return height=0;
        }
        const int newDpi=static_cast<int>(GetDpiForWindow(host));
        if (dpi!=newDpi) {dpi=newDpi;refreshFonts();}
        RECT rc{};GetClientRect(host,&rc);
        const int width=rc.right;
        const int side=px(10), gap=px(5), h=px(32), y=px(7);
        const int menuW=px(101), addW=px(117);
        const int addX=width-side-addW;
        int x=side+menuW+gap;
        place(menuButton,side,y,menuW,h);
        place(add,addX,y,addW,h);
        const size_t current=indexOf(*data,data->selected);
        std::array<size_t,3> next={0,1,2};
        if (current>2) next[2]=current;
        int space=0, count=0;
        for (size_t i:next) {
            if(i>=data->entries.size()) break;
            space+=std::min(px(176),measure(data->entries[i].name)+px(30))+gap;
            ++count;
        }
        const int available=addX-gap-x;
        if (space>available) { next={current,SIZE_MAX,SIZE_MAX};count=1; }
        mapping=next;
        for (int j=0;j<3;++j) {
            if (j>=count) {mapping[j]=SIZE_MAX;ShowWindow(tabs[j],SW_HIDE);continue;}
            const auto& server=data->entries[mapping[j]];
            int w=std::max(px(40),std::min({px(176),measure(server.name)+px(30),addX-gap-x}));
            place(tabs[j],x,y,w,h);
            x+=w+gap;
        }
        const bool wrap=addX-x-px(12)<std::min(px(310),measure(data->selected)+px(8));
        height=px(wrap?68:46);
        if (wrap) place(address,side+px(6),px(39),std::max(1,width-2*side-px(12)),px(23));
        else place(address,x+px(3),y,std::max(1,addX-x-px(13)),h);
        controlsText();
        InvalidateRect(host,nullptr,FALSE);
        for (HWND child : {menuButton,add,address,tabs[0],tabs[1],tabs[2]}) InvalidateRect(child,nullptr,FALSE);
        return height;
    }
    void paintBand(HDC dc,RECT rc) const {
        if (!height) return;
        rc.bottom=height-1;paint(dc,rc,plane);
        rc.top=height-1;rc.bottom=height;paint(dc,rc,line);
    }
    bool draw(const DRAWITEMSTRUCT& item) const {
        if (!host || !data) return false;
        if (item.CtlType==ODT_MENU) {drawMenu(item);return true;}
        const auto id=item.CtlID;
        if (id<serversButton || id>addressLabel) return false;
        HDC dc=item.hDC;
        RECT r=item.rcItem;
        paint(dc,r,plane);
        const int cy=(r.top+r.bottom)/2;
        const bool down=(item.itemState&ODS_SELECTED)!=0;
        if (id==addressLabel) {
            text(dc,r,data->selected,captionFont,muted,height>px(50)?DT_LEFT:DT_RIGHT);
            return true;
        }
        if (id==serversButton || id==addButton) {
            const bool adding=id==addButton;
            pill(dc,r,down?soft:panel,down?accent:line);
            icon(dc,adding?px(17):r.right-px(17),cy,adding?accent:muted,adding);
            r.left+=px(adding?31:13);
            text(dc,r,adding?L"Add server":L"Servers",strong,adding?accent:white);
        } else {
            const auto index=mapping[id-tab0];
            if (index>=data->entries.size()) return true;
            const auto& s=data->entries[index];
            const bool active=data->selected==s.origin;
            if (active || down) pill(dc,r,soft,down?accent:soft);
            r.left+=px(7);r.right-=px(7);
            text(dc,r,s.name,strong,active?accent:muted,DT_CENTER);
        }
        if ((item.itemState&ODS_FOCUS) && !(item.itemState&ODS_NOFOCUSRECT)) {
            auto focus=item.rcItem;InflateRect(&focus,-px(3),-px(3));DrawFocusRect(dc,&focus);
        }
        return true;
    }
    bool measureMenu(MEASUREITEMSTRUCT& item) const {
        if (!host || item.CtlType!=ODT_MENU) return false;
        RECT rc{};GetClientRect(host,&rc);
        item.itemWidth=std::max(px(254),std::min(px(375),static_cast<int>(rc.right)-px(52)));
        item.itemHeight=px(item.itemID>=chooseBase?54:37);
        return true;
    }
    UINT menu() const {
        if (!host || !data || data->entries.empty()) return 0;
        HMENU list=CreatePopupMenu(); if (!list) return 0;
        HBRUSH menuBrush=CreateSolidBrush(panel);
        MENUINFO mi{sizeof(mi)};mi.fMask=MIM_BACKGROUND|MIM_STYLE;mi.hbrBack=menuBrush;mi.dwStyle=MNS_NOCHECK;
        SetMenuInfo(list,&mi);
        UINT id=chooseBase;
        for (const auto& s:data->entries) push(list,id++,s.name+L"   "+s.origin);
        AppendMenuW(list,MF_SEPARATOR,0,nullptr);
        push(list,addButton,action(addButton));
        push(list,addressCmd,action(addressCmd));
        push(list,reconnectCmd,action(reconnectCmd));
        if (!data->entries[indexOf(*data,data->selected)].pinned) {
            push(list,renameCmd,action(renameCmd));
            push(list,removeCmd,action(removeCmd));
        }
        AppendMenuW(list,MF_SEPARATOR,0,nullptr);
        push(list,releaseCmd,action(releaseCmd));
        RECT r{};GetWindowRect(menuButton,&r);
        const auto command=TrackPopupMenuEx(list,TPM_RETURNCMD|TPM_LEFTALIGN|TPM_TOPALIGN|TPM_RIGHTBUTTON,
            r.left,r.bottom+px(5),host,nullptr);
        DestroyMenu(list);DeleteObject(menuBrush);
        return static_cast<UINT>(command);
    }
    size_t tab(UINT command) const {return mapping[command-tab0];}
    bool buttonFocused() const {
        const HWND focus=GetFocus();
        return focus && (focus==menuButton || focus==add ||
            std::find(tabs.begin(),tabs.end(),focus)!=tabs.end());
    }
    void cycle(bool backwards) const {
        std::vector<HWND> list{menuButton};
        for (auto tab:tabs) if (IsWindowVisible(tab)) list.push_back(tab);
        list.push_back(add);
        const auto i=std::find(list.begin(),list.end(),GetFocus())-list.begin();
        SetFocus(list[(static_cast<size_t>(i)+(backwards?list.size()-1:1))%list.size()]);
    }
};
} // namespace desktop
