//! Tests of the runner's health check, the sandbox's wake-up probe.

mod support;

use reqwest::StatusCode;

use support::{Home, runner, start};

#[tokio::test(flavor = "multi_thread")]
async fn runner_answers_its_health_check_once_it_serves() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    assert_eq!(runner.healthy().await, StatusCode::OK);
}
