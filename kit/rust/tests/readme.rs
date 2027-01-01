/// The code in the readme is the example, which is built and tested.
#[test]
fn readme() {
    let at = |name: &str| {
        std::fs::read_to_string(format!("{}/{name}", env!("CARGO_MANIFEST_DIR"))).unwrap()
    };
    let readme = at("README.md");
    for (language, name) in [
        ("toml", "examples/lockers/Cargo.toml"),
        ("rust", "examples/lockers/src/lib.rs"),
    ] {
        // Whoever has the crate from elsewhere names it in another way.
        let code = at(name).replace(
            r#"{ path = "../.." }"#,
            r#"{ git = "https://github.com/zackpollard/firstline" }"#,
        );
        assert!(
            readme.contains(&format!("```{language}\n{code}```\n")),
            "README.md doesn't have {name} as it is"
        );
    }
}
