"use strict";
const $ = id => document.getElementById(id);
const key = location.hash.slice(1);
history.replaceState(null, "", location.pathname);
const screenView = $("screen");
let state, frameEpoch, lastURL, lastTabs, queue=Promise.resolve(), frameTime=0;
async function send(path, data) {
  const res=await fetch(path, {method:"POST", headers:{"Content-Type":"application/json",
    Authorization:"Bearer "+key},body:JSON.stringify(data),cache:"no-store"});
  if(res.status===401) throw Error("Open the private link from the terminal again.");
  if(!res.ok) throw Error("Live session unavailable.");
  if(path==="/frame") return res;
  const value=await res.json();
  if(value.error) throw Error(value.error);
  return value;
}
function notice(e){$("notice").textContent=e.message || "Connection lost.";}
function render(s){
  state=s;
  const manual=s.control==="owner";
  $("play").hidden=!s.demo || !manual || s.playing;
  $("badge").textContent=manual?"You have control":"Orion has control";
  $("control").textContent=manual?"Allow Orion":"Take control";
  $("control").classList.toggle("take",!manual);
  $("control").disabled=!!(s.playing && manual);
  $("activity").textContent=s.action+(s.busy?"…":"");
  const mode = s.mode === "visible" ? "Desktop" : "Headless";
  $("mode").textContent=(s.demo?"Local demo":"Private session")+"   /   "+mode+"   /   "+s.tabs.length+" tab"+(s.tabs.length===1?"":"s");
  screenView.classList.toggle("manual",manual);
  $("hint").textContent=manual?"Click into the live page to type, paste or scroll. Orion cannot read the page while you have control.":"Take control before entering private details. Wait for the control indicator to change.";
  $("blocked").textContent=s.blocked.length?"Blocked origins · "+s.blocked.join("  "):"";
  const current=s.tabs.find(t=>t.active);
  if(document.activeElement!==$("address")) $("address").value=current?.origin==="blank"?"":current?.origin || "";
  $("address").disabled=$("go").disabled=!manual;
  $("close").disabled=!manual || !current;
  const signature=JSON.stringify([s.tabs,manual]);
  if(signature!==lastTabs){
    lastTabs=signature;
    $("tabs").replaceChildren(...s.tabs.map(t=>{
      const b=document.createElement("button");
      b.textContent=t.tab+"   "+t.origin.replace("https://","");
      b.setAttribute("aria-pressed",String(t.active));
      b.disabled=!manual && !t.active;
      b.onclick=()=>action("switch",{tab:t.tab});
      return b;
    }));
  }
  if(!current || s.epoch!==frameEpoch) screenView.hidden=true;
  $("empty").textContent=!current?"Open an approved address":current.origin==="blank"?"Ready for navigation":"Updating view…";
}
function action(op,more={}){
  if(["click","wheel","key","text"].includes(op) &&
     (screenView.hidden || frameEpoch!==state?.epoch || Date.now()-frameTime>1000)){
    notice(Error("Waiting for a fresh frame. Try again once the page is visible."));
    return;
  }
  const epoch=(op==="open"||op==="switch"||op==="close"||op==="demo")?state?.epoch:frameEpoch;
  if(!state || (!["take","resume"].includes(op) && state.control!=="owner")) return;
  $("notice").textContent="";
  queue=queue.then(async()=>{
    const result=await send("/owner",{op,epoch,...more});
    if(result.epoch>=state.epoch)render(result);
  }).catch(notice);
}
async function refresh(){
  const started=performance.now();
  try{
    const s=await send("/owner",{op:"state"});
    if(!state || s.epoch>=state.epoch) render(s);
    if(s.active && !document.hidden){
      const res=await send("/frame",{});
      if(res.status===200){
        const epoch=Number(res.headers.get("X-Frame-Epoch"));
        const blob=await res.blob();
        if(epoch===state.epoch && performance.now()-started<1000){
          const url=URL.createObjectURL(blob);
          screenView.src=url;
          if(lastURL)URL.revokeObjectURL(lastURL);
          lastURL=url;
          frameEpoch=epoch;frameTime=Date.now();
          screenView.hidden=false;
        }
      }
    }
    if(Date.now()-frameTime>1000) screenView.hidden=true;
  }catch(e){
    notice(e);screenView.hidden=true;$("control").disabled=true;
    $("badge").textContent="Disconnected";
    if(!key)return;
  }
  // One capture at a time, paced from the start of the previous frame.
  setTimeout(refresh,document.hidden?1000:Math.max(12,80-(performance.now()-started)));
}
$("play").onclick=()=>action("demo");
$("control").onclick=()=>action(state.control==="owner"?"resume":"take");
$("close").onclick=()=>action("close");
$("go").onclick=()=>action("open",{url:$("address").value.trim()});
$("address").onkeydown=e=>{if(e.key==="Enter")$("go").click();};
screenView.onclick=e=>{
  if(state?.control!=="owner" || Date.now()-frameTime>2500)return;
  const b=screenView.getBoundingClientRect();
  screenView.focus({preventScroll:true});
  action("click",{x:Math.floor(1280*(e.clientX-b.left)/b.width), y:Math.floor(720*(e.clientY-b.top)/b.height)});
};
screenView.addEventListener("wheel",e=>{
  if(state?.control==="owner"){e.preventDefault();action("wheel",{dy:e.deltaY});}
},{passive:false});
screenView.onkeydown=e=>{
  if(state?.control!=="owner" || e.isComposing || e.metaKey || e.altKey)return;
  if(e.ctrlKey){
    if(e.key==="a"){e.preventDefault();action("key",{key:"Control+a"});}
    return;
  }
  if(e.key.length===1){e.preventDefault();action("text",{text:e.key});}
  else if(["Tab","Enter","Escape","Backspace","Delete","ArrowLeft","ArrowRight","ArrowUp","ArrowDown"].includes(e.key)){
    e.preventDefault();action("key",{key:e.key==="Tab"&&e.shiftKey?"Shift+Tab":e.key});
  }
};
screenView.onpaste=e=>{
  if(state?.control==="owner"){e.preventDefault();action("text",{text:e.clipboardData.getData("text/plain")});}
};
if(key)refresh();else notice(Error("Open the private link printed by Orion Live."));
