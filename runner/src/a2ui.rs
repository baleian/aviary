//! The A2UI agent SDK, which the runner runs in QuickJS. It turns what an
//! agent writes in A2UI Express into A2UI messages, checks them against the
//! catalog of agents and the surfaces that the turn has drawn, as the
//! renderer of the console would, and keeps what is right.

use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, LazyLock, OnceLock};
use std::time::{Duration, Instant};

use rquickjs::{CatchResultExt, CaughtError, Context, Ctx, FromJs, Function, Object, Runtime};
use serde_json::{Value, json};

/// The SDK and what the runner calls of it, bundled by runner/a2ui.
const SDK: &str = include_str!("../a2ui/dist/a2ui.js");

/// The catalog that agents draw with, as an A2UI catalog document in a list.
/// The web UI writes it from the catalogs that it draws with.
const CATALOGS: &str = include_str!("../../web/src/a2ui/agent-catalogs.json");

/// The skill that teaches agents to draw, which runner/a2ui writes with the
/// SDK: the text of each of its files by its path.
const SKILL: &str = include_str!("../a2ui/dist/skill.json");

/// How long a call of the SDK may run.
const LONGEST: Duration = Duration::from_secs(10);
/// How much memory the SDK may hold.
const MEMORY: usize = 256 * 1024 * 1024;

/// What a call of the agent may draw in a turn.
pub struct Rules<'a> {
    /// Bytes of a message.
    pub message: usize,
    /// Bytes of all the messages of a turn.
    pub turn: usize,
    /// Surfaces that a turn creates.
    pub surfaces: usize,
    /// The surface that the call waits on, which the turn must have.
    pub waits: Option<&'a str>,
}

/// The SDK, loaded when an agent first draws.
static LOADED: OnceLock<Result<Sdk, String>> = OnceLock::new();

/// The time from which the deadline of a call counts.
static EPOCH: LazyLock<Instant> = LazyLock::new(Instant::now);

struct Sdk {
    context: Context,
    /// When the running call has to end, in milliseconds since EPOCH.
    deadline: Arc<AtomicU64>,
}

impl Sdk {
    fn load() -> Result<Self, String> {
        let failed =
            |error: rquickjs::Error| format!("The runner could not load the A2UI SDK: {error}");
        let runtime = Runtime::new().map_err(failed)?;
        runtime.set_memory_limit(MEMORY);
        let deadline = Arc::new(AtomicU64::new(u64::MAX));
        let ends = deadline.clone();
        runtime.set_interrupt_handler(Some(Box::new(move || {
            since_epoch() > ends.load(Ordering::Relaxed)
        })));
        let context = Context::full(&runtime).map_err(failed)?;
        let sdk = Self { context, deadline };
        sdk.context
            .with(|ctx| {
                ctx.eval::<(), _>(SDK).catch(&ctx).map_err(described)?;
                a2ui(&ctx, "load")?
                    .call::<_, ()>((CATALOGS,))
                    .catch(&ctx)
                    .map_err(described)
            })
            .map_err(|error| format!("The runner could not load the A2UI SDK: {error}"))?;
        Ok(sdk)
    }

    /// Calls a function of the SDK's global with text arguments, within the
    /// time that a call may run, and returns what it returns.
    fn call<R>(&self, name: &str, arguments: &[&str]) -> Result<R, String>
    where
        R: for<'js> FromJs<'js>,
    {
        self.deadline.store(
            since_epoch() + LONGEST.as_millis() as u64,
            Ordering::Relaxed,
        );
        let returned = self.context.with(|ctx| {
            let arguments = rquickjs::function::Rest(arguments.to_vec());
            a2ui(&ctx, name)?
                .call::<_, R>((arguments,))
                .catch(&ctx)
                .map_err(described)
        });
        self.deadline.store(u64::MAX, Ordering::Relaxed);
        returned
    }
}

/// Returns a function of the SDK's global.
fn a2ui<'js>(ctx: &Ctx<'js>, name: &str) -> Result<Function<'js>, String> {
    ctx.globals()
        .get::<_, Object>("a2ui")
        .and_then(|a2ui| a2ui.get::<_, Function>(name))
        .map_err(|error| format!("{name} of the A2UI SDK: {error}"))
}

/// Returns what a JavaScript error says, without where it was thrown.
fn described(error: CaughtError<'_>) -> String {
    match error {
        CaughtError::Exception(exception) => exception
            .message()
            .filter(|message| !message.is_empty())
            .unwrap_or_else(|| exception.to_string()),
        CaughtError::Value(value) => format!("{value:?}"),
        CaughtError::Error(error) => error.to_string(),
    }
}

fn since_epoch() -> u64 {
    EPOCH.elapsed().as_millis() as u64
}

/// Returns the files of the skill that teaches agents to draw, by their
/// paths in it.
pub fn skill() -> Vec<(String, String)> {
    let files: serde_json::Map<String, Value> =
        serde_json::from_str(SKILL).expect("parse skill.json");
    files
        .into_iter()
        .map(|(path, text)| (path, text.as_str().unwrap_or_default().to_owned()))
        .collect()
}

/// Draws in the turn what a call of the agent draws, in A2UI Express, if all
/// of it is right and keeps to the rules, and returns its A2UI messages. Otherwise it draws none of it, and the error says
/// what is wrong.
pub fn draw(turn: &str, text: &str, rules: &Rules) -> Result<Vec<Value>, String> {
    let sdk = LOADED.get_or_init(Sdk::load).as_ref()?;
    let rules = json!({
        "message": rules.message,
        "turn": rules.turn,
        "surfaces": rules.surfaces,
        "waits": rules.waits,
    })
    .to_string();
    let drawn: String = sdk.call("draw", &[turn, text, &rules])?;
    serde_json::from_str(&drawn).map_err(|error| format!("The A2UI SDK returned {error}"))
}

/// Forgets what the turn has drawn.
pub fn end(turn: &str) {
    if let Some(Ok(sdk)) = LOADED.get() {
        let _ = sdk.call::<()>("end", &[turn]);
    }
}
