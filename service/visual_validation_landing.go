package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html/template"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	VisualValidationLandingModeKey    = "VisualValidationLandingEnabled"
	VisualValidationLandingHostKey    = "VisualValidationLandingHost"
	VisualValidationLandingCompanyKey = "VisualValidationLandingCompanyName"
	visualValidationLandingTokenBytes = 32
	visualValidationLandingPath       = "/visual-validation/landing"
)

var ErrVisualValidationLandingTokenInvalid = errors.New("visual validation landing token is invalid or expired")

// 火山官方 authorization 页面公开使用的 AES-256 密钥，用于将 pl 解为最终 KYC 链接。
// 该密钥属于上游页面协议值，不承担服务端秘密保护职责；最终链接仍只在认证跳转时提供给浏览器。
const visualValidationKYCKeyBase64 = "rPzRIJbzXNux2P+OnesUu6YcZUqtperNjo6gthSqjBc="

// 页面按火山认证 H5 的实际结构保持简洁：标题、主体信息卡、授权勾选和开始按钮。
const visualValidationLandingHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,minimum-scale=1,maximum-scale=1,user-scalable=no,viewport-fit=cover"><title>{{.Company}}</title><style>
html{font-size:50px}body{margin:0;min-width:320px;background:#f9f9fb;color:#090911;font-family:"PingFang SC",-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}*{box-sizing:border-box}button{font-family:"PingFang SC",-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}main{position:relative;width:100%;min-height:100vh;overflow:hidden;background:#f9f9fb}.hero{padding-top:1.08rem;text-align:center}.title{margin:0;color:#0b0b0f;font-size:.4rem;font-weight:500;letter-spacing:.006rem;line-height:.56rem}.desc{margin:.24rem .56rem 0;color:#787c91;font-size:.26rem;font-weight:400;letter-spacing:.006rem;line-height:.44rem}.card{width:calc(100% - .48rem);min-height:1.68rem;margin:.64rem .24rem 0;padding:.24rem .32rem;overflow:hidden;background:#fff;border-radius:.32rem}.apply-line{display:flex;align-items:center;height:.44rem;overflow:hidden}.company-icon{flex:0 0 auto;width:.32rem;height:.32rem;margin-right:.08rem}.company{max-width:4.2rem;overflow:hidden;color:#090911;font-size:.26rem;font-weight:400;letter-spacing:.006rem;line-height:.44rem;text-overflow:ellipsis;white-space:nowrap}.apply-text{margin-left:.08rem;color:#6e718c;font-size:.26rem;font-weight:400;letter-spacing:.006rem;line-height:.44rem;opacity:.8;white-space:nowrap}.card-title{margin-top:.24rem;color:#090911;font-size:.4rem;font-weight:500;letter-spacing:.006rem;line-height:.52rem;opacity:.8}.footer{position:fixed;right:0;bottom:.5rem;left:0;display:flex;flex-direction:column;align-items:center;gap:.32rem}.agreement-row{display:flex;align-items:flex-start;gap:.16rem;width:100%;padding:0 .48rem}.check{position:relative;flex:0 0 auto;width:.32rem;height:.32rem;margin:.04rem 0 0;border:.02rem solid #dde2e9;border-radius:50%;background:transparent;appearance:none}.check:checked{border-color:#5252ff;background:#5252ff}.check:checked:after{position:absolute;top:.045rem;left:.095rem;width:.08rem;height:.15rem;border:solid #fff;border-width:0 .025rem .025rem 0;transform:rotate(45deg);content:""}.agreement-text{flex:1;color:#aeafc2;font-size:.24rem;font-weight:400;letter-spacing:.006rem;line-height:.4rem;text-align:justify}.agreement-text a{color:#5252ff;font-size:.24rem;text-decoration:none}.actions{display:flex;gap:.32rem;width:100%;padding:0 .48rem}.actions button{flex:1;min-width:0;height:.88rem;padding:0;border:0;border-radius:.64rem;font-size:.28rem;font-weight:500;letter-spacing:.006rem;line-height:.44rem;white-space:nowrap}.cancel{color:#42464e;background:#fff;box-shadow:0 0 0 .02rem #dde2e9,0 .04rem .02rem 0 #00000014}.confirm{color:#fff;background:#5252ff}.confirm:disabled{color:#fff;background:#acb4ff}.support{margin-top:.28rem;color:#787c91;font-size:.24rem;font-weight:400;letter-spacing:.006rem;line-height:.4rem;text-align:center}.overlay{position:fixed;inset:0;z-index:10;background:rgb(0 0 0 / 45%)}.drawer{position:absolute;right:0;bottom:0;left:0;height:70vh;overflow:hidden;background:#fff;border-radius:.32rem .32rem 0 0}.close{position:absolute;top:.32rem;right:.32rem;z-index:1;width:.48rem;height:.48rem;padding:0;border:0;background:transparent;color:#42464e;font-size:.36rem;line-height:.48rem}.drawer-header{height:1.16rem;padding-top:.64rem;color:#090911;font-size:.36rem;font-weight:500;letter-spacing:.00108rem;line-height:.52rem;text-align:center}.article{height:calc(100% - 1.16rem);overflow-y:auto;padding:.32rem .48rem;color:#0c0d0e;font-size:.26rem;letter-spacing:.00078rem;line-height:.44rem}.article-title{margin:0;font-size:.26rem;font-weight:500;line-height:.44rem;text-align:center}.updated{display:flex;justify-content:flex-end;margin-top:.26rem;font-size:.2rem;letter-spacing:.0006rem;line-height:.36rem;white-space:nowrap}.updated-label{color:#0c0d0e;font-weight:500}.updated-value{color:#737a87;font-weight:400}.section-title{margin:.4rem 0 0;color:#0c0d0e;font-size:.26rem;font-weight:500;letter-spacing:.00078rem;line-height:.44rem}.article-body{margin-top:.26rem}.paragraph{margin:0;color:#0c0d0e;font-size:.26rem;font-weight:400;letter-spacing:.00078rem;line-height:.44rem;text-align:left}.paragraph+.paragraph{margin-top:.24rem}.paragraph strong{font-weight:600}.paragraph a{color:#5252ff;word-break:break-all;text-decoration:none}.error-content{display:flex;flex-direction:column;align-items:center;gap:1.2rem;padding-top:4.4rem;text-align:center}.error-info{display:flex;flex-direction:column;align-items:center;gap:.24rem;width:100%}.error-icon{width:2.4rem;height:2.4rem}.error-desc{width:100%;margin:0;color:#787c91;font-size:.26rem;font-weight:400;letter-spacing:.006rem;line-height:.44rem}.retry{height:.72rem;padding:.14rem .32rem;border:.02rem solid #d7daea;border-radius:.12rem;background:transparent;color:#3f3f51;font-size:.26rem;font-weight:500;letter-spacing:.006rem;line-height:.4rem}
</style></head><body><script>(function(){function resize(){var n=document.documentElement,w=Math.min(window.innerWidth||375,n.clientWidth||375);n.style.fontSize=Math.min(w/375*50,64)+"px"}resize();window.addEventListener("resize",resize);window.addEventListener("orientationchange",resize)})();</script><main>
{{if .Expired}}<section class="error-content"><div class="error-info"><img class="error-icon" src="data:image/svg+xml;base64,PHN2ZyB3aWR0aD0iMTIwIiBoZWlnaHQ9IjEyMCIgdmlld0JveD0iMCAwIDEyMCAxMjAiIGZpbGw9Im5vbmUiIHhtbG5zPSJodHRwOi8vd3d3LnczLm9yZy8yMDAwL3N2ZyI+CjxnIGZpbHRlcj0idXJsKCNmaWx0ZXIwX2lfMzQwN18xMjE2MjUpIj4KPGNpcmNsZSBjeD0iNTkuOTk5OCIgY3k9IjU5Ljk5OTgiIHI9IjQ1LjQzNjMiIGZpbGw9InVybCgjcGFpbnQwX3JhZGlhbF8zNDA3XzEyMTYyNSkiLz4KPGNpcmNsZSBjeD0iNTkuOTk5OCIgY3k9IjU5Ljk5OTgiIHI9IjQ1LjQzNjMiIGZpbGw9InVybCgjcGFpbnQxX3JhZGlhbF8zNDA3XzEyMTYyNSkiLz4KPC9nPgo8cGF0aCBkPSJNOC4wMDAwMSA2MC41MTIyQzguMDAwMDEgODguOTQ4IDMxLjI4MTIgMTEyIDYwIDExMkM4OC43MTg4IDExMiAxMTIgODguOTQ4IDExMiA2MC41MTIyQzExMiA1MC4wNTc5IDg4LjcxODggNDEuNTgzIDYwIDQxLjU4M0M0NS42NzMgNDEuNTgzIDMyLjY5OTIgNDMuNjkyMiAyMy4yOTQxIDQ3LjEwNDFDMTkuNDY3MyA0OC40OTI0IDE2LjIzMTIgNTAuMDk2NCAxMy43MzUzIDUxLjg2MTciIHN0cm9rZT0idXJsKCNwYWludDJfbGluZWFyXzM0MDdfMTIxNjI1KSIgc3Ryb2tlLXdpZHRoPSIxLjA4MzMzIi8+CjxwYXRoIGQ9Ik02MC4xMDk5IDEwNS40MzZDMzQuOTU1MiAxMDUuNDM2IDE0LjU2MzMgODUuMDkzNSAxNC41NjMzIDU5Ljk5OTdDMTQuNTYzMyAzNC45MDYgMzQuOTU1MiAxNC41NjM1IDYwLjEwOTkgMTQuNTYzNUM2OS4zNTc5IDE0LjU2MzUgNzYuODU1IDM0LjkwNiA3Ni44NTUgNTkuOTk5OEM3Ni44NTUgNzIuNTE4NCA3NC45ODkyIDgzLjg1NDUgNzEuOTcwOSA5Mi4wNzI0QzcwLjc0MjggOTUuNDE2MiA2OS4zMjM5IDk4LjI0MzggNjcuNzYyMyAxMDAuNDI1IiBzdHJva2U9InVybCgjcGFpbnQzX2xpbmVhcl8zNDA3XzEyMTYyNSkiIHN0cm9rZS13aWR0aD0iMS4wODMzMyIvPgo8cGF0aCBkPSJNMTEyIDU5LjQ4NjhDMTEyIDMxLjA1MTEgODguNzE4OCA3Ljk5OTM1IDYwIDcuOTk5MzVDMzEuMjgxMiA3Ljk5OTM1IDggMzEuMDUxMSA4IDU5LjQ4NjhDOCA2OS45NDExIDMxLjI4MTIgNzguNDE2IDYwIDc4LjQxNkM3NC4zMjcgNzguNDE2IDg3LjMwMDggNzYuMzA2OCA5Ni43MDU5IDcyLjg5NDlDMTAwLjUzMyA3MS41MDY2IDEwMy43NjkgNjkuOTAyNyAxMDYuMjY1IDY4LjEzNzQiIHN0cm9rZT0idXJsKCNwYWludDRfbGluZWFyXzM0MDdfMTIxNjI1KSIgc3Ryb2tlLXdpZHRoPSIxLjA4MzMzIi8+CjxwYXRoIGQ9Ik01OS44OTAxIDE0LjU2NEM4NS4wNDQ4IDE0LjU2NCAxMDUuNDM3IDM0LjkwNjUgMTA1LjQzNyA2MC4wMDAyQzEwNS40MzcgODUuMDk0IDg1LjA0NDggMTA1LjQzNyA1OS44OTAxIDEwNS40MzdDNTAuNjQyMSAxMDUuNDM3IDQzLjE0NSA4NS4wOTQgNDMuMTQ1IDYwLjAwMDJDNDMuMTQ1IDQ3LjQ4MTYgNDUuMDEwOCAzNi4xNDU1IDQ4LjAyOTEgMjcuOTI3NkM0OS4yNTcyIDI0LjU4MzggNTAuNjc2MSAyMS43NTYyIDUyLjIzNzcgMTkuNTc1MyIgc3Ryb2tlPSJ1cmwoI3BhaW50NV9saW5lYXJfMzQwN18xMjE2MjUpIiBzdHJva2Utd2lkdGg9IjEuMDgzMzMiLz4KPGRlZnM+CjxmaWx0ZXIgaWQ9ImZpbHRlcjBfaV8zNDA3XzEyMTYyNSIgeD0iMTQuNTYzNSIgeT0iMTQuNTYzNSIgd2lkdGg9IjkwLjg3MjYiIGhlaWdodD0iOTAuODcyMSIgZmlsdGVyVW5pdHM9InVzZXJTcGFjZU9uVXNlIiBjb2xvci1pbnRlcnBvbGF0aW9uLWZpbHRlcnM9InNSR0IiPgo8ZmVGbG9vZCBmbG9vZC1vcGFjaXR5PSIwIiByZXN1bHQ9IkJhY2tncm91bmRJbWFnZUZpeCIvPgo8ZmVCbGVuZCBtb2RlPSJub3JtYWwiIGluPSJTb3VyY2VHcmFwaGljIiBpbjI9IkJhY2tncm91bmRJbWFnZUZpeCIgcmVzdWx0PSJzaGFwZSIvPgo8ZmVDb2xvck1hdHJpeCBpbj0iU291cmNlQWxwaGEiIHR5cGU9Im1hdHJpeCIgdmFsdWVzPSIwIDAgMCAwIDAgMCAwIDAgMCAwIDAgMCAwIDAgMCAwIDAgMCAxMjcgMCIgcmVzdWx0PSJoYXJkQWxwaGEiLz4KPGZlT2Zmc2V0Lz4KPGZlR2F1c3NpYW5CbHVyIHN0ZERldmlhdGlvbj0iNS4zNDk3NSIvPgo8ZmVDb21wb3NpdGUgaW4yPSJoYXJkQWxwaGEiIG9wZXJhdG9yPSJhcml0aG1ldGljIiBrMj0iLTEiIGszPSIxIi8+CjxmZUNvbG9yTWF0cml4IHR5cGU9Im1hdHJpeCIgdmFsdWVzPSIwIDAgMCAwIDAuMzIxNTY5IDAgMCAwIDAgMC4zMjE1NjkgMCAwIDAgMCAxIDAgMCAwIDEgMCIvPgo8ZmVCbGVuZCBtb2RlPSJub3JtYWwiIGluMj0ic2hhcGUiIHJlc3VsdD0iZWZmZWN0MV9pbm5lclNoYWRvd18zNDA3XzEyMTYyNSIvPgo8L2ZpbHRlcj4KPHJhZGlhbEdyYWRpZW50IGlkPSJwYWludDBfcmFkaWFsXzM0MDdfMTIxNjI1IiBjeD0iMCIgY3k9IjAiIHI9IjEiIGdyYWRpZW50VW5pdHM9InVzZXJTcGFjZU9uVXNlIiBncmFkaWVudFRyYW5zZm9ybT0idHJhbnNsYXRlKDQ2LjA3NTcgNTcuNDM0OCkgcm90YXRlKDIuMDM1MDQpIHNjYWxlKDcyLjIzMDYgNTguOTg1NykiPgo8c3RvcCBvZmZzZXQ9IjAuNTg2OTc4IiBzdG9wLWNvbG9yPSIjRjlGOUZCIi8+CjxzdG9wIG9mZnNldD0iMSIgc3RvcC1jb2xvcj0iIzUyNTJGRiIvPgo8L3JhZGlhbEdyYWRpZW50Pgo8cmFkaWFsR3JhZGllbnQgaWQ9InBhaW50MV9yYWRpYWxfMzQwN18xMjE2MjUiIGN4PSIwIiBjeT0iMCIgcj0iMSIgZ3JhZGllbnRVbml0cz0idXNlclNwYWNlT25Vc2UiIGdyYWRpZW50VHJhbnNmb3JtPSJ0cmFuc2xhdGUoNTkuOTk5OCA1OC45MDA1KSByb3RhdGUoOTApIHNjYWxlKDMwLjA0NjYpIj4KPHN0b3Agc3RvcC1jb2xvcj0iIzUyNTJGRiIvPgo8c3RvcCBvZmZzZXQ9IjEiIHN0b3AtY29sb3I9IiNGOUY5RkIiIHN0b3Atb3BhY2l0eT0iMCIvPgo8L3JhZGlhbEdyYWRpZW50Pgo8bGluZWFyR3JhZGllbnQgaWQ9InBhaW50Ml9saW5lYXJfMzQwN18xMjE2MjUiIHgxPSIzLjc5NDEzIiB5MT0iODguNTI3NCIgeDI9Ijk4LjYwODgiIHkyPSI5NS4wOTE1IiBncmFkaWVudFVuaXRzPSJ1c2VyU3BhY2VPblVzZSI+CjxzdG9wIHN0b3AtY29sb3I9IiNGOUY5RkIiIHN0b3Atb3BhY2l0eT0iMCIvPgo8c3RvcCBvZmZzZXQ9IjEiIHN0b3AtY29sb3I9IiM1MjUyRkYiLz4KPC9saW5lYXJHcmFkaWVudD4KPGxpbmVhckdyYWRpZW50IGlkPSJwYWludDNfbGluZWFyXzM0MDdfMTIxNjI1IiB4MT0iMzUuMzI3MiIgeTE9IjEwOS4xMTEiIHgyPSIyOS42NjEzIiB5Mj0iMjYuMjU0OCIgZ3JhZGllbnRVbml0cz0idXNlclNwYWNlT25Vc2UiPgo8c3RvcCBzdG9wLWNvbG9yPSIjRjlGOUZCIiBzdG9wLW9wYWNpdHk9IjAiLz4KPHN0b3Agb2Zmc2V0PSIxIiBzdG9wLWNvbG9yPSIjNTI1MkZGIi8+CjwvbGluZWFyR3JhZGllbnQ+CjxsaW5lYXJHcmFkaWVudCBpZD0icGFpbnQ0X2xpbmVhcl8zNDA3XzEyMTYyNSIgeDE9IjExNi4yMDYiIHkxPSIzMS40NzE2IiB4Mj0iMjEuMzkxMiIgeTI9IjI0LjkwNzUiIGdyYWRpZW50VW5pdHM9InVzZXJTcGFjZU9uVXNlIj4KPHN0b3Agc3RvcC1jb2xvcj0iI0Y5RjlGQiIgc3RvcC1vcGFjaXR5PSIwIi8+CjxzdG9wIG9mZnNldD0iMSIgc3RvcC1jb2xvcj0iIzUyNTJGRiIvPgo8L2xpbmVhckdyYWRpZW50Pgo8bGluZWFyR3JhZGllbnQgaWQ9InBhaW50NV9saW5lYXJfMzQwN18xMjE2MjUiIHgxPSI4NC42NzI4IiB5MT0iMTAuODg5IiB4Mj0iOTAuMzM4NyIgeTI9IjkzLjc0NTIiIGdyYWRpZW50VW5pdHM9InVzZXJTcGFjZU9uVXNlIj4KPHN0b3Agc3RvcC1jb2xvcj0iI0Y5RjlGQiIgc3RvcC1vcGFjaXR5PSIwIi8+CjxzdG9wIG9mZnNldD0iMSIgc3RvcC1jb2xvcj0iIzUyNTJGRiIvPgo8L2xpbmVhckdyYWRpZW50Pgo8L2RlZnM+Cjwvc3ZnPgo=" alt=""><p class="error-desc">visual validate UID not found or expired</p></div><button class="retry" type="button" onclick="history.back()">返回重试</button></section>{{else}}<section class="hero"><h1 class="title">您正在进行真人认证</h1></section><section class="card"><div class="apply-line"><img class="company-icon" src="data:image/svg+xml;base64,PHN2ZyBwcmVzZXJ2ZUFzcGVjdFJhdGlvPSJub25lIiB3aWR0aD0iMTAwJSIgaGVpZ2h0PSIxMDAlIiBvdmVyZmxvdz0idmlzaWJsZSIgc3R5bGU9ImRpc3BsYXk6IGJsb2NrOyIgdmlld0JveD0iMCAwIDE2IDE2IiBmaWxsPSJub25lIiB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciPgo8ZyBpZD0iRnJhbWUgMjE0NzI0MTM4MyI+CjxwYXRoIGlkPSJSZWN0YW5nbGUgMjEzMTM1NDc3MiIgZD0iTTguNSAxNC41QzYuMzUyMDggMTQuNSA0LjY0NzgzIDE0LjUgMi40OTk5MSAxNC41TTguNSAxNC41SDEzLjQ5OTlNOC41IDE0LjVWMTEuNU0yLjQ5OTkxIDE0LjVWNEw4LjUgMS41VjguNU0yLjQ5OTkxIDE0LjVIMC45OTk5MDVNMTMuNDk5OSAxNC41VjUuNUw4LjQ5OTkxIDQuNUw4LjUgOC41TTEzLjQ5OTkgMTQuNUgxNC45OTk5TTguNSA4LjVIMTEuNDk5OU04LjUgOC41VjExLjVNOC41IDExLjVIMTEuNDk5OU0zLjk5OTkxIDYuNUg2Ljk5OTkxTTMuOTk5OTEgOUg2Ljk5OTkxTTMuOTk5OTEgMTEuNUg2Ljk5OTkxIiBzdHJva2U9InZhcigtLXN0cm9rZS0wLCAjMEIwQjBGKSIgc3Ryb2tlLWxpbmVqb2luPSJyb3VuZCIvPgo8L2c+Cjwvc3ZnPgo=" alt=""><span class="company">{{.Company}}</span><span class="apply-text">申请使用</span></div><div class="card-title">您的人脸信息</div></section><p class="desc">通过生成式AI为您提供视频生成服务</p><section class="footer"><div class="agreement-row"><input id="agreement" class="check" type="checkbox"><span class="agreement-text">请阅读并同意<a id="agreement-link" href="#privacy">《个人信息处理授权声明》</a></span></div><div class="actions"><button class="cancel" type="button" onclick="history.back()">取消</button><button id="start" class="confirm" type="button" disabled>开始认证</button></div><div class="support">火山引擎提供技术支持</div></section><div id="privacy" class="overlay" hidden><section class="drawer" role="dialog" aria-modal="true" aria-labelledby="privacy-title"><button id="close" class="close" type="button" aria-label="关闭">×</button><div class="drawer-header">用户授权协议</div><article class="article"><h2 id="privacy-title" class="article-title">个人信息处理授权声明</h2><div class="updated"><span class="updated-label">更新时间：</span><span class="updated-value">2026年6月18日</span></div><h3 class="section-title">提示条款</h3><div class="article-body"><p class="paragraph">为向您提供本次 AI 视频生成服务，<strong>{{.Company}}</strong>，将在本次服务所必需的范围内，处理您主动提交或授权提供的个人信息，包括您上传的人脸图片、视频、音频等素材信息，以及实现相关功能所必需的其他信息。<strong>具体个人信息类型以相关产品页面展示、功能说明及实际收集情况为准。</strong></p><p class="paragraph">前述个人信息将仅用于完成真人识别或同人认证、开展 AI 视频生成相关的识别、分析、建模、合成、编辑及生成。</p><p class="paragraph"><strong>{{.Company}}</strong>委托火山引擎提供真人识别和同人认证技术支持服务，相关人脸信息处理规则详见：<a href="https://www.volcengine.com/docs/82379/2307807?lang=zh" target="_blank" rel="noreferrer">火山引擎真人认证与同人认证技术服务的人脸信息处理规则</a>。<strong>火山引擎仅在提供前述技术支持服务所必需的范围内处理您的个人信息</strong>。</p><p class="paragraph">除上述授权目的和处理范围外，<strong>{{.Company}}</strong>关于个人信息处理的其他事项，包括处理规则、保存期限、安全保障措施及您依法享有的相关权利等，均适用<strong>{{.Company}}</strong>《隐私政策》。</p><p class="paragraph">当您点击“同意”“确认授权”或“开始生成”或以其他明示方式确认本声明时，即表示您已充分阅读、理解并同意上述内容。</p></div></article></section></div><script>(()=>{const a=document.getElementById("agreement"),l=document.getElementById("agreement-link"),o=document.getElementById("privacy"),c=document.getElementById("close"),s=document.getElementById("start");a.addEventListener("change",()=>{s.disabled=!a.checked});l.addEventListener("click",e=>{e.preventDefault();o.hidden=false});c.addEventListener("click",()=>{o.hidden=true});o.addEventListener("click",e=>{if(e.target===o)o.hidden=true});s.addEventListener("click",()=>{if(a.checked)window.location.replace({{.KycURL}})})})()</script>{{end}}
</main></body></html>`

type visualValidationLandingView struct {
	Company string
	KycURL  template.JS
	Expired bool
}

func VisualValidationLandingEnabled() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return strings.EqualFold(strings.TrimSpace(common.OptionMap[VisualValidationLandingModeKey]), "true")
}

func visualValidationLandingHost() string {
	common.OptionMapRWMutex.RLock()
	host := strings.TrimSpace(common.OptionMap[VisualValidationLandingHostKey])
	common.OptionMapRWMutex.RUnlock()
	if host == "" {
		host = strings.TrimSpace(system_setting.TaskPublicAddress)
	}
	if host == "" {
		host = strings.TrimSpace(system_setting.ServerAddress)
	}
	return strings.TrimRight(host, "/")
}

func visualValidationLandingCompany() string {
	common.OptionMapRWMutex.RLock()
	company := strings.TrimSpace(common.OptionMap[VisualValidationLandingCompanyKey])
	common.OptionMapRWMutex.RUnlock()
	return company
}

func ValidateVisualValidationLandingHost(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("visual validation landing host must be an HTTP(S) origin without path, query, or fragment")
	}
	return nil
}

func newVisualValidationLandingToken() (string, error) {
	buf := make([]byte, visualValidationLandingTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func resolveVisualValidationTargetURL(rawH5Link string) (string, error) {
	rawH5Link = strings.TrimSpace(rawH5Link)
	parsed, err := url.Parse(rawH5Link)
	if err != nil || parsed.Hostname() == "" || !strings.EqualFold(parsed.Scheme, "https") {
		return "", errors.New("visual validation H5 link is invalid")
	}
	pl := strings.TrimSpace(parsed.Query().Get("pl"))
	if pl == "" {
		return rawH5Link, nil
	}
	key, err := decodeBase64URL(visualValidationKYCKeyBase64)
	if err != nil || len(key) != 32 {
		return "", errors.New("visual validation KYC key is invalid")
	}
	payload, err := decodeBase64URL(pl)
	if err != nil || len(payload) <= 12+16 {
		return "", errors.New("visual validation pl is invalid")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(payload) <= gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("visual validation pl is invalid")
	}
	plaintext, err := gcm.Open(nil, payload[:gcm.NonceSize()], payload[gcm.NonceSize():], nil)
	if err != nil || len(plaintext) == 0 {
		return "", errors.New("visual validation pl cannot be decrypted")
	}
	target := strings.TrimSpace(string(plaintext))
	targetURL, err := url.Parse(target)
	if err != nil || targetURL.Hostname() == "" || !strings.EqualFold(targetURL.Scheme, "https") || targetURL.User != nil {
		return "", errors.New("visual validation KYC link is invalid")
	}
	return targetURL.String(), nil
}

func decodeBase64URL(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	value = strings.NewReplacer("-", "+", "_", "/").Replace(value)
	value += strings.Repeat("=", (4-len(value)%4)%4)
	return base64.StdEncoding.Strict().DecodeString(value)
}

func IssueVisualValidationLandingURL(tokenID int, bytedToken, kycURL string, expiresAt int64) (string, error) {
	kycURL = strings.TrimSpace(kycURL)
	if kycURL == "" || expiresAt <= common.GetTimestamp() {
		return "", ErrVisualValidationLandingTokenInvalid
	}
	host := visualValidationLandingHost()
	if err := ValidateVisualValidationLandingHost(host); err != nil || host == "" {
		if err != nil {
			return "", err
		}
		return "", errors.New("visual validation landing host is not configured")
	}
	token, err := newVisualValidationLandingToken()
	if err != nil {
		return "", err
	}
	if err := model.SetVisualValidationLandingMapping(tokenID, bytedToken, kycURL, token); err != nil {
		return "", err
	}
	return host + visualValidationLandingPath + "?access_token=" + url.QueryEscape(token), nil
}

func RenderVisualValidationLanding(token string) (string, bool, error) {
	h5Link, found, err := model.GetVisualValidationLandingKYCURL(token, common.GetTimestamp())
	if err != nil {
		return "", false, err
	}
	view := visualValidationLandingView{Company: visualValidationLandingCompany(), Expired: !found}
	if found {
		encoded, marshalErr := common.Marshal(h5Link)
		if marshalErr != nil {
			return "", false, marshalErr
		}
		view.KycURL = template.JS(encoded)
	}
	tmpl, err := template.New("visual-validation-landing").Parse(visualValidationLandingHTML)
	if err != nil {
		return "", false, err
	}
	var output strings.Builder
	if err := tmpl.Execute(&output, view); err != nil {
		return "", false, err
	}
	return output.String(), found, nil
}
