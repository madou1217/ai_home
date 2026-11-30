// UI Automation selection only. Never emulate Ctrl+C or read password values.
#include <windows.h>
#include <UIAutomation.h>
#include <oleauto.h>
#include <cstdlib>
#include <cstring>
#include <string>
static char* utf8(const wchar_t* s,int n) {
    int bytes=WideCharToMultiByte(CP_UTF8,0,s,n,nullptr,0,nullptr,nullptr);
    if(bytes<=0)return nullptr;
    char* p=(char*)malloc(bytes+1); if(!p)return nullptr;
    WideCharToMultiByte(CP_UTF8,0,s,n,p,bytes,nullptr,nullptr);p[bytes]=0;return p;
}
extern "C" char* lingua_uia_selection(char** error) {
    HRESULT init=CoInitializeEx(nullptr,COINIT_MULTITHREADED);
    if(FAILED(init)){*error=_strdup("UI Automation initialization failed");return nullptr;}
    IUIAutomation* uia=nullptr; IUIAutomationElement* element=nullptr;
    IUIAutomationTextPattern* pattern=nullptr; IUIAutomationTextRangeArray* ranges=nullptr;
    char* result=nullptr; BOOL password=FALSE; int pid=0; int count=0;
    const char* reason="当前应用未提供选中文字；可主动复制后使用剪贴板翻译。";
    HRESULT hr=CoCreateInstance(CLSID_CUIAutomation,nullptr,CLSCTX_INPROC_SERVER,IID_PPV_ARGS(&uia));
    if(SUCCEEDED(hr)&&uia && SUCCEEDED(uia->GetFocusedElement(&element))&&element){
        if(FAILED(element->get_CurrentIsPassword(&password))||password){reason="安全输入框或无法确认安全性的控件不允许翻译。";}
        else if(SUCCEEDED(element->get_CurrentProcessId(&pid))&&pid!=(int)GetCurrentProcessId()&&
                SUCCEEDED(element->GetCurrentPatternAs(UIA_TextPatternId,IID_PPV_ARGS(&pattern)))&&pattern&&
                SUCCEEDED(pattern->GetSelection(&ranges))&&ranges&&SUCCEEDED(ranges->get_Length(&count))&&count>0){
            IUIAutomationTextRange* range=nullptr;
            if(SUCCEEDED(ranges->GetElement(0,&range))&&range){
                BSTR value=nullptr;
                if(SUCCEEDED(range->GetText(80001,&value))&&value){
                    const auto len=SysStringLen(value);
                    if(len>80000)reason="选区过长，请缩小选区。";
                    else if(len>0)result=utf8(value,(int)len);
                    SysFreeString(value);
                }
                range->Release();
            }
        }
    }
    if(ranges)ranges->Release();if(pattern)pattern->Release();if(element)element->Release();if(uia)uia->Release();
    CoUninitialize();if(!result)*error=_strdup(reason);return result;
}
extern "C" void lingua_selection_free(char* p){free(p);}
