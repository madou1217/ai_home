/* Lingua shared SSE transport: used by the inference clients and WebUI.
 * The consumer defines terminal events; EOF is never a successful terminal. */
(()=>{
 async function consume(url,init,{signal,onData,check,onOpen=()=>{},timeout=300,firstMs=25000,idleMs=30000,maxBuffer=2000000}){
  const controller=new AbortController();let reader,timer,total,expired='',terminal=false,buffer='';
  const abort=()=>controller.abort(signal?.reason);
  if(signal?.aborted)abort();else signal?.addEventListener('abort',abort,{once:true});
  const arm=(ms,reason)=>{clearTimeout(timer);timer=setTimeout(()=>{expired=reason;controller.abort();},ms);};
  total=setTimeout(()=>{expired='total';controller.abort();},Math.max(5,Math.min(300,timeout))*1000);
  try{
   arm(firstMs,'first');
   const response=await fetch(url,{...init,signal:controller.signal});
   await check(response);
   if(!response.body||!/^text\/event-stream(?:\s*;|$)/i.test(response.headers.get('content-type')||''))throw Object.assign(Error('服务未返回 SSE 流式响应'),{code:'translation_stream_required'});
   reader=response.body.getReader();const decoder=new TextDecoder();
   onOpen();
   const emit=block=>{
    const data=block.split(/\r?\n/).filter(l=>l.startsWith('data:')).map(l=>l.slice(5).replace(/^ /,'')).join('\n');
    if(data.trim()){terminal=onData(data)===true;arm(idleMs,'idle');}
   };
   while(!terminal){
    const {value,done}=await reader.read();
    if(controller.signal.aborted)throw new DOMException('Cancelled','AbortError');
    buffer+=decoder.decode(value||new Uint8Array(),{stream:!done});
    let m;
    while(!terminal&&(m=/\r?\n\r?\n/.exec(buffer))){emit(buffer.slice(0,m.index));buffer=buffer.slice(m.index+m[0].length);}
    if(buffer.length>maxBuffer)throw Error('响应事件过大');
    if(done){if(!terminal&&buffer.trim())emit(buffer);break;}
   }
   if(!terminal)throw Object.assign(Error('翻译响应提前结束，已保留部分译文'),{code:'translation_stream_incomplete'});
  }catch(error){
   if(expired)throw Object.assign(Error(expired==='first'?'等待服务首个事件超时':expired==='idle'?'流式输出中断超时':'翻译总时长超时'),{code:'translation_stream_timeout'});
   throw error;
  }finally{
   clearTimeout(timer);clearTimeout(total);signal?.removeEventListener('abort',abort);
   controller.abort();if(reader){try{await reader.cancel();}catch{}reader.releaseLock();}
  }
 }
 globalThis.LinguaSSE={consume};
})();
