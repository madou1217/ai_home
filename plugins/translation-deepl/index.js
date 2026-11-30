'use strict';

const CONTRIBUTION = "aih.translation.deepl.translate";
const descriptor = {
  "contractVersion": 1,
  "id": "plugin-deepl",
  "label": "DeepL (Plugin)",
  "capabilities": {
    "operations": [
      "selection",
      "batch",
      "page",
      "replace"
    ],
    "streaming": false,
    "detection": false,
    "sourceAuto": true,
    "glossary": false,
    "formality": true
  },
  "auth": {
    "modes": [
      "api-key"
    ],
    "required": true,
    "fields": [
      "apiKey"
    ]
  },
  "config": {
    "fields": [
      "apiKey",
      "endpoint"
    ],
    "modelSource": "service",
    "defaultModel": "default",
    "fieldDefinitions": {
      "apiKey": {
        "label": "API Key",
        "secret": true,
        "required": true
      },
      "endpoint": {
        "label": "服务地址",
        "format": "url",
        "placeholder": "留空自动选择 Free / Pro"
      }
    }
  },
  "metadata": {
    "accessLabel": "DeepL API Free / Pro",
    "accessDescription": "服务端插件执行；上游返回完整译文，不模拟流式增量。",
    "transport": "plugin"
  }
};

function buildRequest(v,c) {
 const target=normalize(v.target,{'zh-Hans':'ZH-HANS','zh-Hant':'ZH-HANT','en':'EN-US','pt':'PT-PT'}).toUpperCase();
 const body={text:[v.text],target_lang:target,show_billed_characters:true,formality:({'formal':'prefer_more','casual':'prefer_less'})[v.formality]||'default'};
 if(!automatic(v.source))body.source_lang=normalize(v.source,{'zh-Hans':'ZH','zh-Hant':'ZH'}).toUpperCase();
 return {url:endpoint(c.endpoint,c.apiKey.endsWith(':fx')?'https://api-free.deepl.com':'https://api.deepl.com','/v2/translate'),headers:{Authorization:'DeepL-Auth-Key '+c.apiKey},body};
}
function parseResult(r) {
 if(r?.translations?.length!==1)return null;
 const t=r.translations[0],n=t.billed_characters;
 return {text:t.text,...(Number.isSafeInteger(n)&&n>=0?{usage:{billedCharacters:n}}:{})};
}

const MAX_OUTPUT = 2 * 1024 * 1024;
const normalize = (code,map) => map[code] || code;
const automatic = code => !code || code.toLowerCase()==='auto';
function endpoint(value, fallback, path) {
  const url = new URL(value || fallback);
  if (!['http:','https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) throw Error('invalid_endpoint');
  const prefix = url.pathname.replace(/\/+$/, '');
  url.pathname = prefix.endsWith(path) ? prefix : prefix + path;
  return url;
}
function failure(code,status=0,retryable=false) { return {error:{code,status,retryable}}; }
function httpFailure(status) {
  return failure(status===401||status===403?'translation_auth_failed':status===429?'translation_rate_limited':status===456?'translation_quota_exceeded':'translation_plugin_failed',status,status===408||status===425||status===429||status>=500);
}
async function readJSON(response) {
  let length=0; const parts=[];
  for await (const chunk of response.body) {
    length+=chunk.byteLength;
    if(length>MAX_OUTPUT) throw Error('response_too_large');
    parts.push(Buffer.from(chunk));
  }
  return JSON.parse(Buffer.concat(parts).toString('utf8'));
}
async function translate(value,ctx) {
  const config=value.config||{};
  if (descriptor.config.fields.some(k=>descriptor.config.fieldDefinitions[k].required&&!String(config[k]||'').trim()) || typeof value.text!=='string' || !value.text.trim() || typeof value.target!=='string' || !value.target || !descriptor.capabilities.operations.includes(value.operation)) return failure('translation_config_invalid');
  let request;
  try {request=buildRequest(value,config);} catch (_) {return failure('translation_config_invalid');}
  try {
    const response=await fetch(request.url,{method:'POST',redirect:'error',signal:ctx.signal,headers:{'content-type':'application/json',...request.headers},body:JSON.stringify(request.body)});
    if(!response.ok){await response.body?.cancel();return httpFailure(response.status);}
    const result=parseResult(await readJSON(response));
    if(!result || typeof result.text!=='string' || !result.text.trim() || Buffer.byteLength(result.text)>MAX_OUTPUT) return failure('translation_response_invalid',0,true);
    return result;
  } catch (_) {return ctx.signal.aborted?failure('translation_aborted'):failure('translation_plugin_failed',0,true);}
}
module.exports={apply(ctx){ctx.aih.register(CONTRIBUTION,(value,context)=>{
 if(value?.schemaVersion!==1)return failure('translation_config_invalid');
 if(value.kind==='describe')return descriptor;
 if(value.kind!=='translate'||value.provider!==descriptor.id||value.stream===true)return failure('translation_config_invalid');
 return translate(value,context);
});}};
