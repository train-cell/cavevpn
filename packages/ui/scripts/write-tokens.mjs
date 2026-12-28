import fs from "node:fs";
import { tokensCss } from "../src/tokens.ts";

fs.writeFileSync(new URL("../src/styles/tokens.css", import.meta.url), tokensCss());
