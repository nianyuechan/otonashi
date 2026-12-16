package pluginkit

// poster.go is the shared full-bleed illustration poster used by the meme index
// and every menu card. The card hands its validated background to .backdrop; the
// body itself stays transparent and nothing fetches a network subresource.
//
// The layer stack is deliberate: the backdrop is an opaque-ish picture, the
// container is a barely tinted sheet, the header and stat tiles add a little more
// milk, and rows keep a thin light border so text stays legible on any picture.
// Every block shares --grid-pad so titles, tiles, rows and the footer line up on
// the same left/right grid.

// PosterGlassCSS is the component stylesheet shared by the menu/poster cards.
// Templates inject it as a trusted CSS value and only add their own row or
// notice rules. It contains no url() reference of its own: a card that has no
// picture keeps the gradient backdrop instead of a broken subresource.
const PosterGlassCSS = `*{margin:0;padding:0;box-sizing:border-box}
html,body{background:transparent}
body{position:relative;width:700px;min-height:100vh;padding:24px;font-family:"Microsoft YaHei","PingFang SC",sans-serif;color:#EEF1FF;text-shadow:0 1px 5px rgba(0,0,0,.32)}
.backdrop{position:absolute;inset:24px;overflow:hidden;border-radius:22px;z-index:0;pointer-events:none;background-color:rgba(27,31,59,.06);background-image:linear-gradient(160deg,rgba(27,31,59,.24) 0%,rgba(38,43,82,.14) 55%,rgba(47,52,100,.08) 100%);background-size:cover;background-position:center;background-repeat:no-repeat}
.container{--grid-pad:12px;--glass-edge:rgba(184,179,251,.30);position:relative;z-index:1;width:100%;min-height:calc(100vh - 48px);display:flex;flex-direction:column;overflow:hidden;border-radius:22px;padding:20px 24px;background:rgba(20,23,50,.07);backdrop-filter:blur(2px) saturate(1.10);-webkit-backdrop-filter:blur(2px) saturate(1.10)}
.header{border:1px solid var(--glass-edge);border-radius:16px;padding:10px calc(var(--grid-pad) - 1px);background:rgba(20,23,50,.10);backdrop-filter:blur(5px);-webkit-backdrop-filter:blur(5px)}
.title{font-size:26px;line-height:32px;font-weight:750;color:#F6F7FF;letter-spacing:.03em;text-shadow:0 2px 8px rgba(0,0,0,.38)}
.subtitle{margin-top:3px;font-size:12px;line-height:17px;color:#D5DAF2;letter-spacing:.04em}
.stats{display:flex;gap:12px;margin-top:18px}
.stat{flex:1;border:1px solid var(--glass-edge);background:rgba(235,185,219,.10);border-radius:14px;padding:10px calc(var(--grid-pad) - 1px);backdrop-filter:blur(7px) saturate(1.08);-webkit-backdrop-filter:blur(7px) saturate(1.08)}
.stat b{display:block;font-size:24px;line-height:30px;color:#FFE3F3}
.stat span{display:block;font-size:12px;line-height:17px;color:#DDE2F6}
.section-title{margin:14px 0 10px;padding:0 var(--grid-pad);font-size:13px;line-height:20px;font-weight:700;color:#D0C8F0;letter-spacing:.16em;text-shadow:0 1px 6px rgba(0,0,0,.40)}
.row{display:flex;align-items:center;gap:10px;padding:7px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:10px;background:rgba(18,22,46,.11);backdrop-filter:blur(3px);-webkit-backdrop-filter:blur(3px)}
.row .icon{width:32px;height:32px;flex:0 0 32px;display:block;border-radius:8px;background-repeat:no-repeat;background-size:320px auto;box-shadow:0 1px 2px rgba(0,0,0,.24)}
.row .icon-img{width:32px;height:32px;flex:0 0 32px;display:block;border-radius:8px;object-fit:contain;background:rgba(255,255,255,.92);box-shadow:0 1px 2px rgba(0,0,0,.24)}
.row .copy{flex:1;min-width:0;display:block}
.row .head{display:flex;align-items:center;gap:10px;min-width:0}
.row .name{display:block;font-size:14px;line-height:18px;font-weight:700;color:#F3E9FF;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.row .pill{flex:0 0 auto;display:inline-flex;align-items:center;padding:0 8px;border-radius:999px;background:rgba(235,185,219,.20);border:1px solid rgba(235,185,219,.36);color:#FFE3F3;font-size:12px;line-height:16px;white-space:nowrap;backdrop-filter:blur(4px);-webkit-backdrop-filter:blur(4px)}
.row .desc{display:block;margin-top:2px;font-size:12px;line-height:16px;color:#DCE1F5;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.row .meta{flex:0 0 auto;margin-left:auto;font-size:11px;line-height:16px;color:#DCE1F5;text-align:right;white-space:nowrap}
.rows{display:flex;flex-direction:column}
.usage{padding:6px calc(var(--grid-pad) - 1px);border:1px solid var(--glass-edge);border-radius:12px;background:rgba(15,19,40,.15);backdrop-filter:blur(9px);-webkit-backdrop-filter:blur(9px)}
.footer{margin-top:auto;padding:8px calc(var(--grid-pad) - 1px) 11.625px;min-height:46px;display:flex;align-items:flex-end;justify-content:space-between;border:1px solid var(--glass-edge);border-radius:16px;background:rgba(15,19,40,.10);font-size:12px;line-height:18px;color:#DCE1F5;letter-spacing:.08em;backdrop-filter:blur(5px);-webkit-backdrop-filter:blur(5px)}
.footer span{transform:translateY(.5px)}`
