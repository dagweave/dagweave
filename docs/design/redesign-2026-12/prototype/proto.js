// Prototype behaviour only: the keyboard and copy rules the spec requires of the real app.
(function(){
var log=document.querySelector(".log[data-land=first-error]");
if(log){var f=log.querySelector(".first");if(f){log.scrollTop=log.scrollTop+f.getBoundingClientRect().top-log.getBoundingClientRect().top-3*19-6;}
else{var l2=document.querySelector(".log[data-land=end]");if(l2)l2.scrollTop=l2.scrollHeight;}
document.querySelectorAll("[data-roving]").forEach(function(list){var b=[].slice.call(list.querySelectorAll(".sb"));
list.addEventListener("keydown",function(e){var i=b.indexOf(document.activeElement);if(i<0)return;if(e.key==="ArrowDown"){b[Math.min(i+1,b.length-1)].focus();e.preventDefault();}if(e.key==="ArrowUp"){b[Math.max(i-1,0)].focus();e.preventDefault();}});
b.forEach(function(x){x.addEventListener("click",function(){b.forEach(function(y){y.setAttribute("aria-current","false");});x.setAttribute("aria-current","step");});});});
// R5: a copied selection is whole lines, "timestamp level text", never the grid cells.
document.addEventListener("copy",function(e){var s=getSelection();if(!s||s.isCollapsed)return;var lines=[].slice.call(document.querySelectorAll(".log .ln")).filter(function(n){return s.containsNode(n,true);});if(!lines.length)return;e.clipboardData.setData("text/plain",lines.map(function(n){return n.getAttribute("data-raw");}).join("\n"));e.preventDefault();});
document.addEventListener("keydown",function(e){var t=e.target,typing=t&&/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName);if(e.key==="Escape"){document.querySelectorAll("[aria-expanded=true]").forEach(function(b){b.setAttribute("aria-expanded","false");});}
if(typing)return;if(e.key==="?"){var h=document.querySelector("[data-help]");if(h)h.click();}});
document.querySelectorAll(".chip.git").forEach(function(c){c.addEventListener("click",function(){c.setAttribute("aria-expanded",c.getAttribute("aria-expanded")==="true"?"false":"true");});});
document.querySelectorAll("[aria-disabled=true]").forEach(function(b){b.addEventListener("click",function(e){e.preventDefault();});});
})();
