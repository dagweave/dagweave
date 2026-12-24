// Prototype behaviour only: the keyboard, copy and focus rules the spec requires of the real app.
(function(){
var $$=function(s,r){return [].slice.call((r||document).querySelectorAll(s));};
// R1: the log is a real scrolling pane; land on the first error (3 lines of context above), the hit, or the end.
var log=document.querySelector(".log[data-land]");
if(log){var land=log.getAttribute("data-land"),t=null;
if(land==="first-error")t=log.querySelector("mark.cur")||log.querySelector(".first");
if(t){log.scrollTop=log.scrollTop+t.getBoundingClientRect().top-log.getBoundingClientRect().top-3*19-6;}
else if(land==="end"||land==="first-error"){log.scrollTop=log.scrollHeight;}}
// R3: the step list is one tab stop; arrow keys move between steps, a click selects one.
$$("[data-roving]").forEach(function(list){var b=$$(".sb",list);
list.addEventListener("keydown",function(e){var i=b.indexOf(document.activeElement);if(i<0)return;
if(e.key==="ArrowDown"){b[Math.min(i+1,b.length-1)].focus();e.preventDefault();}
if(e.key==="ArrowUp"){b[Math.max(i-1,0)].focus();e.preventDefault();}});
b.forEach(function(x){x.addEventListener("click",function(){b.forEach(function(y){y.setAttribute("aria-current","false");});x.setAttribute("aria-current","step");});});});
// R5: a copied selection is whole lines, "timestamp level text", never the grid cells.
document.addEventListener("copy",function(e){var s=getSelection();if(!s||s.isCollapsed)return;
var r=s.getRangeAt(0);var lines=$$(".log .ln").filter(function(n){var lr=document.createRange();lr.selectNodeContents(n);return r.compareBoundaryPoints(Range.START_TO_END,lr)>0&&r.compareBoundaryPoints(Range.END_TO_START,lr)<0;});if(!lines.length)return;
e.clipboardData.setData("text/plain",lines.map(function(n){return n.getAttribute("data-raw");}).join("\n"));e.preventDefault();});
// R14, R37: a popover opens from its button and closes with Esc; focus goes back to the button.
function setOpen(btn,open){btn.setAttribute("aria-expanded",open?"true":"false");var p=document.getElementById(btn.getAttribute("aria-controls"));if(p)p.hidden=!open;}
$$("[aria-controls][aria-expanded]").forEach(function(btn){if(!document.getElementById(btn.getAttribute("aria-controls")))return;
btn.addEventListener("click",function(){setOpen(btn,btn.getAttribute("aria-expanded")!=="true");});});
document.addEventListener("keydown",function(e){var t=e.target,typing=t&&/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName);
if(e.key==="Escape"){var cf=document.querySelector(".gitpop .confirm:not([hidden])");
if(cf){closeConfirm(cf);return;}
var open=$$("[aria-controls][aria-expanded=true]");
open.forEach(function(b){setOpen(b,false);});if(open.length)open[0].focus();return;}
if(typing||e.ctrlKey||e.metaKey||e.altKey)return;
if(e.key==="?"){var h=document.querySelector("[data-help]");if(h){setOpen(h,h.getAttribute("aria-expanded")!=="true");}}});
// R36, R37: a click outside the Git popover closes it. Unlink asks first: focus goes to Cancel, Esc closes the question and returns focus to Unlink.
function closeConfirm(cf){cf.hidden=true;var u=document.querySelector("[data-unlink]");if(u){u.setAttribute("aria-expanded","false");u.focus();}}
document.addEventListener("click",function(e){$$(".gitwrap").forEach(function(w){var c=w.querySelector(".chip.git[aria-expanded=true]");if(c&&!w.contains(e.target))setOpen(c,false);});});
$$("[data-unlink]").forEach(function(u){u.addEventListener("click",function(){var cf=document.getElementById("unlinkdlg");cf.hidden=false;u.setAttribute("aria-expanded","true");cf.querySelector("[data-cancel]").focus();});});
$$(".gitpop .confirm").forEach(function(cf){var bs=$$("button",cf);cf.querySelector("[data-cancel]").addEventListener("click",function(){closeConfirm(cf);});
cf.addEventListener("keydown",function(e){if(e.key!=="Tab")return;var f=bs[0],l=bs[bs.length-1];if(e.shiftKey&&document.activeElement===f){l.focus();e.preventDefault();}else if(!e.shiftKey&&document.activeElement===l){f.focus();e.preventDefault();}});
if(!cf.hidden)cf.querySelector("[data-cancel]").focus();});
// R28: a disabled-looking button stays focusable but does nothing.
$$("[aria-disabled=true]").forEach(function(b){b.addEventListener("click",function(e){e.preventDefault();});});
})();
