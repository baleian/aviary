// Stands in for Node's fs, and for what the SDK imports from url and util.
// The runner gives the SDK no file system: the SDK needs one only to read
// catalogs from files and to write skills to them.
const none = () => {
  throw new Error("The runner gives the A2UI SDK no file system.");
};
export default new Proxy({}, { get: () => none });
export const existsSync = none;
export const lstatSync = none;
export const mkdirSync = none;
export const readFileSync = none;
export const readdirSync = none;
export const realpathSync = none;
export const rmSync = none;
export const statSync = none;
export const writeFileSync = none;
export const fileURLToPath = none;
export const inspect = none;
export const promisify = none;
