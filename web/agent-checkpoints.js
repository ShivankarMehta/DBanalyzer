(() => {
  const panel = get("assistant-checkpoints");
  const refresh = get("assistant-checkpoints-refresh");
  const status = get("assistant-checkpoints-status");
  const detail = get("assistant-checkpoint-detail");
  const call = input => post("/agent-checkpoints", input);
  const expires = value => new Date(value * 1000).toLocaleString();

  function showCheckpoint(target, checkpoint) {
    if (!checkpoint) {
      target.append(node("p", "No completed checkpoint yet."));
      return;
    }
    target.append(node("p", checkpoint.summary));
    if (checkpoint.next) target.append(node("p", "Next step · " + checkpoint.next));
    if (checkpoint.figures?.length) {
      const wrapper = node("div", undefined, "table-wrap");
      wrapper.append(reportResultTable({
        headers: ["Figure","Value","Unit","Evidence reference"],
        rows: checkpoint.figures.map(figure => [figure.label, figure.value, figure.unit ?? "", figure.evidence]),
      }));
      target.append(wrapper);
    }
  }

  async function perform(button, action) {
    if (button.disabled) return;
    button.disabled = true;
    status.textContent = "Loading agent memory…";
    try { await action(); }
    catch (error) { status.textContent = error.message; }
    finally { button.disabled = false; }
  }

  async function load() {
    const [runs, handoffs] = await Promise.all([call({ action:"runs" }), call({ action:"handoffs" })]);
    const runList = get("assistant-checkpoint-runs");
    detail.replaceChildren();
    runList.replaceChildren(...runs.map(run => {
      const row = node("li");
      const open = node("button", "Open latest checkpoint");
      open.type = "button";
      open.addEventListener("click", () => void perform(open, async () => {
        const result = await call({ action:"resume",run_id:run.run_id });
        detail.replaceChildren(node("h4", `${result.title} · step ${result.step}`), node("p", "Run ID · " + result.run_id));
        showCheckpoint(detail, result.checkpoint);
        status.textContent = "";
      }));
      row.append(node("strong", run.title), node("p", `Step ${run.step} · expires ${expires(run.expires)}`),open);
      return row;
    }));
    if (!runs.length) runList.append(node("li", "No saved runs. Start one using the MCP memory tool."));
    const handoffList = get("assistant-handoffs");
    handoffList.replaceChildren(...handoffs.map(item => {
      const article = node("article", undefined, "workspace-card");
      article.append(node("h4", item.title), node("p", `Step ${item.step} · ${item.status} · expires ${expires(item.expires)}`),
        node("p", "Handoff ID · " + item.id));
      showCheckpoint(article, item.checkpoint);
      const actions = node("div", undefined, "report-actions");
      const allowed = item.status === "pending" ? [["Verify and share","verify"],["Reject","reject"]]
        : item.status === "verified" ? [["Revoke sharing","revoke"]] : [];
      for (const [label, action] of allowed) {
        const button = node("button", label);
        button.type = "button";
        button.addEventListener("click", () => void perform(button, async () => {
          if (action === "verify" && !window.confirm("Have you checked the evidence and approved this checkpoint for workspace agents?")) {
            status.textContent = "";
            return;
          }
          await call({ action, id:item.id });
          await load();
        }));
        actions.append(button);
      }
      article.append(actions);
      return article;
    }));
    if (!handoffs.length) handoffList.append(node("p", "No handoffs submitted for this workspace."));
    status.textContent = "";
  }
  refresh.addEventListener("click", () => void perform(refresh, load));
  panel.addEventListener("toggle", () => {
    if (panel.open) void perform(refresh, load);
  });
})();
