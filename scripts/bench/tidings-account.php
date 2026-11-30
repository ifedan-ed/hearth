<?php
// Adds the bench user's mailbox to Tidings as a password account, as
// Tidings' own "Add account" does after checking it (AccountsController).
require '/var/www/html/lib/base.php';
use OCA\Tidings\Service\{Account, AccountStore, StaticCredential};
[$server, $user, $pass] = [getenv('TG_SERVER'), getenv('TG_USER'), getenv('TG_PASS')];
$store = \OC::$server->get(AccountStore::class);
$acc = new Account(Account::newId(), $server, Account::AUTH_PASSWORD, $user, time());
$store->save('bench', $acc);
$store->putCredential('bench', $acc->id, new StaticCredential(Account::AUTH_PASSWORD, $user, $pass));
echo "tidings account {$acc->id}\n";
