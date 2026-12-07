(() => {
  const refresh = get("agent-migrations-refresh");
  const status = get("agent-migrations-status");
  const list = get("agent-migrations-list");
  const action = input => post("/agent-migrations", input);
  const table = (headers, rows) => {
    const wrapper = node("div", undefined, "table-wrap");
    wrapper.append(reportResultTable({headers, rows}));
    return wrapper;
  };
  async function load() {
    const plans = await action({ action: "list" });
    list.replaceChildren(...plans.map(plan => {
      const card = node("article", undefined, "workspace-card");
      card.append(node("h4", `${plan.source} → ${plan.destination}`), node("p", plan.status),
        table(["Source table","Target table","Columns","Foreign-key columns","Login check"],
          plan.tables.map(item => [item.source,item.destination,item.columns,item.foreign_key_columns,item.logins_verified ? "Passed" : "Unavailable"])));
      if (plan.verification?.length) card.append(table(["Table","Status","Copied","Skipped","Source rows","Target rows","Mismatches"],
        plan.verification.map(row => [row.source,row.status,row.copied,row.skipped,row.source_rows ?? "—",row.destination_rows ?? "—",row.mismatches ?? "—"])));
      if (plan.status === "staged") {
        const start = node("button", "Start verified sandbox migration");
        start.type = "button";
        start.addEventListener("click", async () => {
          if (!window.confirm(`Copy the reviewed rows from ${plan.source} to the ${plan.destination} sandbox?`)) return;
          start.disabled = true;
          status.textContent = "Rechecking the sandbox before starting…";
          try {
            await action({ action:"start", id:plan.id, confirm:"START SANDBOX MIGRATION" });
            await load();
          } catch (error) {
            status.textContent = error.message;
            start.disabled = false;
          }
        });
        card.append(start);
      }
      return card;
    }));
    status.textContent = plans.length ? `${plans.length} recent agent migration plans.` : "No staged agent migrations.";
  }
  refresh.addEventListener("click", async () => {
    refresh.disabled = true;
    status.textContent = "Loading reviews…";
    try { await load(); }
    catch (error) { status.textContent = error.message; }
    finally { refresh.disabled = false; }
  });
})();
