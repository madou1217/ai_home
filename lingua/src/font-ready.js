/* Local font warmup, shared by hidden native workbench and quick window.
   A bounded wait never blocks application recovery on a broken font asset. */
(()=>{
 let pending;
 window.LinguaFontsReady=()=>pending??=(document.fonts?Promise.race([
   Promise.all([document.fonts.load('400 13px "AIH Inter"','Lingua API 0123'),document.fonts.load('400 13px "AIH CJK"','翻译语言设置连接')]).then(()=>document.fonts.ready),
   new Promise(resolve=>setTimeout(resolve,1500))
 ]).catch(()=>{}):Promise.resolve());
 void window.LinguaFontsReady();
})();
