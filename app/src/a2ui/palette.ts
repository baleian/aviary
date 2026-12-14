import styles from "./surface.module.css";

// The slots of the categorical palette, which the stylesheet colors.
const SLOTS = 8;
export const slot = (index: number) => styles[`s${(index % SLOTS) + 1}`];
