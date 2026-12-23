// Public values of your own Supabase project. Never put a secret key here.
"use strict";
window.supabaseLogin = {
  url: "https://PROJECT.supabase.co",
  key: "sb_publishable_REPLACE",
  providers: { github: "GitHub" }, // sign-in methods turned on in the project; {} for none
  email: false, // true also offers a sign-in link by email
};
