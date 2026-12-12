export const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
const running = new Set();
const ease = 'cubic-bezier(.22,1,.36,1)';
export function animate(el, frames, options = {}) {
  if (!el || reducedMotion.matches) return null;
  const animation = el.animate(frames, {duration:440, easing:ease, ...options});
  running.add(animation);
  animation.finished.catch(()=>{}).finally(()=>running.delete(animation));
  return animation;
}
reducedMotion.addEventListener('change', () => {
  if (reducedMotion.matches) for (const animation of running) animation.cancel();
});
// Observe natural content, not the frame being animated. This remains correct
// through rapid updates, responsive reflow, and validation messages.
export function fitHeight(frame, content) {
  let last = 0;
  const resize = () => {
    if (!frame.isConnected) return;
    const style=getComputedStyle(frame);
    const height = Math.ceil(content.getBoundingClientRect().height+parseFloat(style.borderTopWidth||0)+parseFloat(style.borderBottomWidth||0));
    if (height > 0 && height !== last) { frame.style.height = height+'px'; last=height; }
  };
  const observer = new ResizeObserver(resize);
  observer.observe(content);resize();
  return () => observer.disconnect();
}
export function enter(el, options={}) {
  return animate(el, [{opacity:0,transform:'translateY(12px)'},{opacity:1,transform:'translateY(0)'}],options);
}
const closing = new WeakMap();
export function openModal(dialog) {
  closing.get(dialog)?.cancel();closing.delete(dialog);dialog.classList.remove('closing');
  if (dialog.open) return;
  dialog.showModal();
  enter(dialog,{duration:260});
}
export function closeModal(dialog) {
  if (!dialog.open || closing.has(dialog)) return;
  const animation=animate(dialog,[{opacity:1,transform:'translateY(0) scale(1)'},{opacity:0,transform:'translateY(8px) scale(.985)'}],{duration:180,easing:'ease-in'});
  if(!animation){dialog.close();return;}
  dialog.classList.add('closing');closing.set(dialog,animation);
  const finish=()=>{if(closing.get(dialog)===animation){closing.delete(dialog);dialog.close();dialog.classList.remove('closing');}};
  animation.finished.then(finish,finish);
}
