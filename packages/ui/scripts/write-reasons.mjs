import fs from "node:fs";
import { TARGET, readTable, reasonsSource } from "./reasons.ts";

fs.writeFileSync(TARGET, reasonsSource(readTable()));
