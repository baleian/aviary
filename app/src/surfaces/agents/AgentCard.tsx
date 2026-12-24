import type { CSSProperties, ReactNode } from "react";
import { Bird } from "../../ui/Bird.tsx";
import { groundOf, usePlumage } from "../../ui/plumage.ts";
import styles from "./AgentCard.module.css";

// An agent as a card: its bird before the ground of its plumage, and under
// that its name, what it does, and at the foot what it runs on and aside.
// badge says what goes on with it, and acts is what is done from the card.
// Without a bird of its own yet it is drawn as the canary of the house.
export function AgentCard({
  name,
  bird,
  look,
  description,
  model,
  aside,
  state,
  badge,
  acts,
}: {
  // The name, or what leads to the agent by it.
  name: ReactNode;
  // Whose bird it is, or the look of another to show in its place.
  bird?: string;
  look?: string;
  description?: string;
  model?: string;
  aside?: ReactNode;
  state: "busy" | "awake" | "asleep";
  badge?: ReactNode;
  acts?: ReactNode;
}) {
  const ground = groundOf(usePlumage(bird, look));
  return (
    <div className={styles.card}>
      <div
        className={styles.sky}
        style={{ "--ground": ground } as CSSProperties}
      >
        <Bird
          key={look ?? bird}
          name={bird}
          look={look}
          size={84}
          state={state}
        />
        {badge && <span className={styles.badge}>{badge}</span>}
        {acts}
      </div>
      <div className={styles.text}>
        <h3>{name}</h3>
        <p>{description}</p>
        <footer>
          <code title={model}>{model}</code>
          {aside && <span>{aside}</span>}
        </footer>
      </div>
    </div>
  );
}
