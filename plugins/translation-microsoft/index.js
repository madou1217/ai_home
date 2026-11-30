'use strict';

const CONTRIBUTION = "aih.translation.microsoft.translate";
const descriptor = {
  "contractVersion": 1,
  "id": "plugin-microsoft",
  "label": "Microsoft Translator (Plugin)",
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
    "formality": false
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
      "region",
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
      "region": {
        "label": "区域",
        "placeholder": "例如 eastasia"
      },
      "endpoint": {
        "label": "服务地址",
        "format": "url",
        "defaultValue": "https://api.cognitive.microsofttranslator.com"
      }
    }
  },
  "metadata": {
    "accessLabel": "Azure Translator",
    "accessDescription": "服务端插件执行；上游返回完整译文，不模拟流式增量。",
    "transport": "plugin"
  }
};

function buildRequest(v,c) {
 const url=endpoint(c.endpoint,'https://api.cognitive.microsofttranslator.com','/translate');
 url.searchParams.set('api-version','3.0');url.searchParams.set('to',v.target);url.searchParams.set('textType','plain');
 if(!automatic(v.source))url.searchParams.set('from',v.source);
 const headers={'Ocp-Apim-Subscription-Key':c.apiKey};
 if(c.region)headers['Ocp-Apim-Subscription-Region']=c.region;
 return {url,headers,body:[{Text:v.text}]};
}
function parseResult(r) {
 if(!Array.isArray(r)||r.length!==1||r[0]?.translations?.length!==1)return null;
 return {text:r[0].translations[0].text};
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
