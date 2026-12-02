import { describe, expect, it } from "vitest";
import fixturesText from "../../schema/fixtures.json?raw";
import schemaText from "../../schema/plan.schema.json?raw";

// The same fixtures are run through the validator in internal/plan.
type Rule = { pattern?: string; minLength?: number; maxLength?: number };
const schema = JSON.parse(schemaText) as { $defs: Record<string, Rule & { properties?: Record<string, { items?: Rule }> }> };
const fixtures = JSON.parse(fixturesText) as Record<string, { accept: string[]; reject: string[] }>;

const rules: Record<string, Rule> = {
  name: schema.$defs.stepName,
  drivePath: schema.$defs.drivePath,
  exclude: schema.$defs.copy.properties!.exclude.items!,
};

const matches = (rule: Rule, s: string) =>
  [...s].length >= (rule.minLength ?? 0) && [...s].length <= (rule.maxLength ?? Infinity) &&
  new RegExp(rule.pattern ?? "", "u").test(s);

describe("plan.schema.json", () => {
  for (const [name, rule] of Object.entries(rules)) {
    it(`agrees with the validator on ${name}`, () => {
      expect(fixtures[name].accept.filter((s) => !matches(rule, s))).toEqual([]);
      expect(fixtures[name].reject.filter((s) => matches(rule, s))).toEqual([]);
    });
  }
});
