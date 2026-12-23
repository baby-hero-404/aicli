// src/client/routing.ts
/** The keys for a choice, and the parts of it that the list no longer offers. Without a list that is every part. */
function selectKeys(list, choice) {
	const selection = {};
	const missing = [];
	const find = (field, from, wanted) => {
		if (!wanted) return;
		const key = from?.find((c) => c.name === wanted)?.key;
		if (key) selection[field] = key;
		else missing.push(wanted);
	};
	const model = (list?.providers.find((p) => p.name === choice.provider))?.models.find((m) => m.rawId === choice.rawModel);
	find("provider", list?.providers, choice.provider);
	if (choice.rawModel) {
		if (model) selection.model = model.key;
		else missing.push(choice.rawModel);
	} else find("model", list?.models, choice.model);
	find("tier", list?.tiers, choice.tier);
	find("effort", list?.efforts, choice.effort);
	find("rawEffort", model?.rawEfforts, choice.rawEffort);
	const fallbacks = (list?.fallbacks ?? []).flatMap((f) => {
		const wanted = choice.fallbacks?.[f.name];
		return wanted ? [wanted === "allow" ? f.key : f.denyKey] : [];
	});
	if (fallbacks.length > 0) selection.fallbacks = fallbacks;
	return {
		selection,
		missing
	};
}
export { selectKeys };
