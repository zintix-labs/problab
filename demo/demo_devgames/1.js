// demo_cascade：觸發那一步標出 Scatter；右側面板顯示觸發與 Scatter 加給、消除次數與 FG 轉數。
// 並示範 layers：gravity 這一步用固定在原位的虛線框標出上一步消掉的位置，剩下的圖標從框裡滑過；
// 往下滑的圖標右上角標出掉了幾列，這個標示跟著圖標一起移動；Wild 後面墊一圈光暈，被圖標蓋住、跟著圖標移動。
(() => {
  const { kv, progress, sym } = DEV.util;
  const T = (en, zh) => DEV.t({ en, zh });
  const scatters = (ctx) => (ctx.act.acttype === "trigger" && ctx.act.ext ? ctx.act.ext.scatter_hits || [] : []);

  // 本 round 到目前這一步為止的消除次數（每次 clear 是一次消除）
  function clears(ctx) {
    const acts = ctx.mode.acts;
    const at = acts.indexOf(ctx.act);
    let n = 0;
    for (let i = 0; i <= at; i++) if (acts[i].round === ctx.act.round && acts[i].acttype === "clear") n++;
    return n;
  }

  const isWild = (ctx, idx) => ctx.screen[idx] >= 0 && sym(ctx, ctx.screen[idx]).startsWith("W");

  // gravity 這一步的標示，每一步算一次：cleared 是上一步（clear）留下的空格，fell 是 idx → 掉了幾列
  let cache = null;
  function drop(ctx) {
    if (cache && cache.act === ctx.act) return cache;
    cache = { act: ctx.act, cleared: new Set(), fell: new Map() };
    if (ctx.act.acttype !== "gravity" || !ctx.prevScreen) return cache;
    ctx.prevScreen.forEach((id, idx) => id >= 0 && sym(ctx, id).startsWith("Z") && cache.cleared.add(idx));
    (DEV.util.motion(ctx) || new Map()).forEach((m, idx) => !m.fade && m.dy < 0 && cache.fell.set(idx, -m.dy));
    return cache;
  }

  DEV.register(1, {
    title: { en: "demo_cascade info", zh: "demo_cascade 資訊" },
    modes: { 0: "BaseGame", 1: "FreeGame" },
    css: `
      body[data-gid="1"] .layer.cleared { outline: 2px dashed var(--mark); outline-offset: -2px; }
      body[data-gid="1"] .layer.halo { inset: -4px; border-radius: 11px; background: var(--sym-w); opacity: .45; }
      body[data-gid="1"] .layer.fell {
        align-items: flex-start; justify-content: flex-end; padding: 2px 5px;
        font-size: 11px; color: var(--mark);
      }
    `,
    layers: [
      // 圖標後面（behind）：比格子大一圈，露出的外圈就是光暈；跟著圖標移動
      { name: "halo", behind: true, follow: true, cls: (idx, ctx) => (isWild(ctx, idx) ? ["halo"] : []) },
      // 固定在原位：不給 follow，落下時框不動，圖標從框裡滑過；z 較大，疊在 fell 上面
      { name: "cleared", z: 1, cls: (idx, ctx) => (drop(ctx).cleared.has(idx) ? ["cleared"] : []) },
      // 跟著圖標移動：和格子一起播落下動態
      {
        name: "fell", follow: true,
        cls: (idx, ctx) => (drop(ctx).fell.has(idx) ? ["fell"] : []),
        text: (idx, ctx) => drop(ctx).fell.has(idx) && `↓${drop(ctx).fell.get(idx)}`,
      },
    ],
    cellClass: (idx, ctx) => (scatters(ctx).includes(idx) ? ["mark"] : []),
    badge: (idx, ctx) => (scatters(ctx).includes(idx) ? "S" : ""),
    panel(ctx) {
      const fixed = ctx.game.fixed;
      const ext = ctx.ext;
      const rows = [
        [T("Triggered", "觸發"), ext ? T("yes", "是") : T("not yet", "尚未")],
        ["Scatter", ext ? ext.scatters : "—"],
      ];
      if (ext) rows.push([T("Scatter pay", "Scatter 加給"), `${fixed.scatter_pay} × ${T("multiplier", "押注倍數")} ${ctx.segment.betmult} = ${fixed.scatter_pay * ctx.segment.betmult}`]);
      rows.push([T("Clears this round", "本 round 消除"), T(`${clears(ctx)} (max ${fixed.max_step})`, `${clears(ctx)} 次（上限 ${fixed.max_step}）`)]);
      let html = kv(rows);
      if (ctx.mode.modeid === 1) html += progress(ctx.act.round + 1, fixed.free_rounds, T("FG spins", "FG 轉數"));
      return html;
    },
  });
})();
